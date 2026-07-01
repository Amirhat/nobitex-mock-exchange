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

// StartSweeper launches the periodic matcher that fills resting limit orders as
// the book crosses them and triggers stop orders. It returns when ctx is done.
func (s *Service) StartSweeper(ctx context.Context) {
	interval := s.matchInterval
	if interval <= 0 {
		interval = 250 * time.Millisecond
	}
	ticker := time.NewTicker(interval)
	go func() {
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
}

func (s *Service) sweep() {
	ctx := context.Background()
	s.mu.Lock()
	defer s.mu.Unlock()

	orders, err := s.store.Orders().List(ctx, repos.OrderFilter{OnlyOpen: true})
	if err != nil {
		return
	}
	for _, o := range orders {
		m, ok := symbols.FromCurrencies(o.SrcCurrency, o.DstCurrency)
		if !ok {
			continue
		}
		switch {
		case o.IsStop():
			s.maybeTriggerStop(ctx, o, m)
		case o.Execution == entities.ExecutionLimit:
			s.executeLimit(ctx, o, m)
		}
	}
}

// maybeTriggerStop converts a stop order to its non-stop form when the last
// trade price crosses the stop price, then executes it.
func (s *Service) maybeTriggerStop(ctx context.Context, o *entities.Order, m symbols.Market) {
	book, ok := s.md.GetBook(m.Dash())
	if !ok || book.LastTradePrice == "" {
		return
	}
	last := money.MustFromString(book.LastTradePrice)
	triggered := false
	if o.Type == entities.SideBuy && last.GreaterThanOrEqual(o.StopPrice) {
		triggered = true
	}
	if o.Type == entities.SideSell && last.LessThanOrEqual(o.StopPrice) {
		triggered = true
	}
	if !triggered {
		return
	}

	if o.Execution == entities.ExecutionStopMarket {
		// Release the stop reservation; market fills debit from balance directly.
		_ = s.release(ctx, o, m, o.Unmatched())
		o.Execution = entities.ExecutionMarket
		_ = s.store.Orders().Update(ctx, o)
		s.logger.Info("stop-market triggered", zap.Int64("order", o.ID))
		s.executeMarket(ctx, o, m)
		return
	}
	// stop-limit keeps its reservation (== a limit reservation) and becomes a limit.
	o.Execution = entities.ExecutionLimit
	_ = s.store.Orders().Update(ctx, o)
	s.logger.Info("stop-limit triggered", zap.Int64("order", o.ID))
	s.executeLimit(ctx, o, m)
}
