package trading

import (
	"context"
	"time"

	"nobitex-exchange/internal/domain/entities"
	"nobitex-exchange/internal/domain/money"
	"nobitex-exchange/internal/domain/symbols"
	"nobitex-exchange/internal/repos"

	"go.uber.org/zap"
)

// StartSweeper launches the periodic matcher and returns a channel that is
// closed once the sweeper has fully stopped (after ctx is done and any
// in-flight pass has completed) — main waits on it before closing the store.
//
// Each pass, under the trading mutex:
//   - pending stop orders are triggered when the last trade price crosses;
//   - limit-behaving orders are re-matched against the live book;
//   - market-behaving orders with no book liquidity are fallback-filled once
//     they are older than the configured fallback delay. Because fallback is
//     sweep-driven (not timer-driven), orders stranded Active by a restart are
//     picked up too.
func (s *Service) StartSweeper(ctx context.Context) <-chan struct{} {
	interval := s.matchInterval
	if interval <= 0 {
		interval = 250 * time.Millisecond
	}
	done := make(chan struct{})
	ticker := time.NewTicker(interval)
	go func() {
		defer close(done)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.sweep()
			}
		}
	}()
	return done
}

func (s *Service) sweep() {
	ctx, cancel := opCtx()
	defer cancel()
	s.mu.Lock()
	defer s.mu.Unlock()

	orders, err := s.store.Orders().List(ctx, repos.OrderFilter{OnlyOpen: true})
	if err != nil {
		s.logger.Warn("sweep: list open orders", zap.Error(err))
		return
	}
	now := time.Now()
	for _, o := range orders {
		m, ok := symbols.FromCurrencies(o.SrcCurrency, o.DstCurrency)
		if !ok {
			continue
		}
		switch {
		case o.StopPending():
			s.maybeTriggerStop(ctx, o, m)
		case o.EffectiveLimit():
			s.executeLimit(ctx, o, m)
		case o.EffectiveMarket():
			if s.executeMarketFill(ctx, o, m) {
				continue
			}
			if now.Sub(o.CreatedAt) >= s.fallbackDelay {
				s.fallbackFill(ctx, o, m)
			}
		}
	}
}

// maybeTriggerStop fires a stop order when the last trade price crosses the
// stop price. Execution stays immutable; the persisted Triggered flag flips the
// order into its market/limit behavior.
func (s *Service) maybeTriggerStop(ctx context.Context, o *entities.Order, m symbols.Market) {
	book, ok := s.md.GetBook(m.Dash())
	if !ok || book.LastTradePrice == "" {
		return
	}
	last := money.MustFromString(book.LastTradePrice)
	if !last.IsPositive() {
		return
	}
	triggered := (o.Type == entities.SideBuy && last.GreaterThanOrEqual(o.StopPrice)) ||
		(o.Type == entities.SideSell && last.LessThanOrEqual(o.StopPrice))
	if !triggered {
		return
	}

	if o.Execution == entities.ExecutionStopMarket {
		// Release the stop reservation BEFORE flipping Triggered (release is
		// reservation-aware); the market fill then debits free balance.
		if err := s.release(ctx, o, m, o.Unmatched()); err != nil {
			s.logger.Error("release on stop trigger", zap.Int64("order", o.ID), zap.Error(err))
			return // keep untriggered; retried next sweep
		}
		o.Triggered = true
		if err := s.store.Orders().Update(ctx, o); err != nil {
			// Reservation already released but the trigger isn't persisted: a
			// re-trigger would release again — release() is now a no-op for a
			// triggered stop-market, but the re-loaded order won't be marked.
			// Cancel defensively rather than risk repeated releases.
			s.logger.Error("persist stop trigger failed, canceling", zap.Int64("order", o.ID), zap.Error(err))
			o.Status = entities.StatusCanceled
			_ = s.store.Orders().Update(ctx, o)
			return
		}
		s.logger.Info("stop-market triggered", zap.Int64("order", o.ID))
		if !s.executeMarketFill(ctx, o, m) && time.Since(o.CreatedAt) >= s.fallbackDelay {
			s.fallbackFill(ctx, o, m)
		}
		return
	}

	// Stop-limit keeps its reservation (identical to a limit reservation).
	o.Triggered = true
	if err := s.store.Orders().Update(ctx, o); err != nil {
		s.logger.Error("persist stop trigger", zap.Int64("order", o.ID), zap.Error(err))
		return // reservation intact; retried next sweep
	}
	s.logger.Info("stop-limit triggered", zap.Int64("order", o.ID))
	s.executeLimit(ctx, o, m)
}
