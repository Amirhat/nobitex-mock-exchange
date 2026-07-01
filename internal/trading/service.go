// Package trading orchestrates the spot order lifecycle: validation, balance
// reservation/settlement (with fees), matching against the live book, persistence
// of orders/trades, and a background sweeper that fills resting limit orders and
// triggers stop orders as the market moves.
//
// A single mutex serialises all order processing, which — together with the
// atomic wallet mutations — keeps balances consistent without distributed
// transactions.
//
// Fee model (real Nobitex): the fee is taken from the asset the trader RECEIVES
// — buy fills pay fee in the base (src) asset, sell fills pay fee in the quote
// (dst) asset. The rate is configurable (default 0.25%). See README for the note
// on the spec's alternative phrasing.
//
// Limit orders fill at their limit price; market orders fill at the book VWAP.
package trading

import (
	"context"
	"sync"
	"time"

	"nobitex-exchange/internal/config"
	"nobitex-exchange/internal/domain/entities"
	"nobitex-exchange/internal/domain/money"
	"nobitex-exchange/internal/domain/symbols"
	"nobitex-exchange/internal/marketdata"
	"nobitex-exchange/internal/matching"
	"nobitex-exchange/internal/repos"

	"github.com/shopspring/decimal"
	"go.uber.org/zap"
)

// Service is the trading engine facade.
type Service struct {
	store         repos.Store
	md            *marketdata.Store
	engine        *matching.Engine
	feeRate       decimal.Decimal
	fallbackDelay time.Duration
	matchInterval time.Duration
	fallbackPrice decimal.Decimal
	logger        *zap.Logger

	mu sync.Mutex
}

// New builds the trading service.
func New(store repos.Store, md *marketdata.Store, cfg *config.Config, logger *zap.Logger) *Service {
	return &Service{
		store:         store,
		md:            md,
		engine:        matching.New(md),
		feeRate:       cfg.Fees.TakerRate(),
		fallbackDelay: cfg.Market.FallbackFillDelay,
		matchInterval: cfg.Market.MatchInterval,
		fallbackPrice: decimal.Zero,
		logger:        logger.With(zap.String("component", "trading")),
	}
}

// Error is a business error mapped to a Nobitex error code + HTTP status.
type Error struct {
	Code    string
	Message string
	HTTP    int
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func badRequest(code, msg string) *Error { return &Error{Code: code, Message: msg, HTTP: 400} }

// PlaceRequest is a validated-on-entry order placement request.
type PlaceRequest struct {
	UserID        int64
	Type          string // buy | sell
	Execution     string // market | limit | stop_market | stop_limit (wire form)
	SrcCurrency   string
	DstCurrency   string
	Price         string
	StopPrice     string
	Amount        string
	ClientOrderID string
}

var wireExecution = map[string]string{
	"market":      entities.ExecutionMarket,
	"limit":       entities.ExecutionLimit,
	"stop_market": entities.ExecutionStopMarket,
	"stop_limit":  entities.ExecutionStopLimit,
}

// PlaceOrder validates, reserves, persists and (for market/limit) matches an order.
func (s *Service) PlaceOrder(ctx context.Context, req PlaceRequest) (*entities.Order, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if req.Type != entities.SideBuy && req.Type != entities.SideSell {
		return nil, badRequest("InvalidOrderType", "type must be buy or sell")
	}
	exec, ok := wireExecution[req.Execution]
	if !ok {
		return nil, badRequest("InvalidOrderType", "unknown execution "+req.Execution)
	}
	if !symbols.IsCurrency(req.SrcCurrency) {
		return nil, badRequest("InvalidCurrency", "The symbol \""+req.SrcCurrency+"\" is not a valid currency.")
	}
	if !symbols.IsCurrency(req.DstCurrency) {
		return nil, badRequest("InvalidCurrency", "The symbol \""+req.DstCurrency+"\" is not a valid currency.")
	}
	market, ok := symbols.FromCurrencies(req.SrcCurrency, req.DstCurrency)
	if !ok {
		return nil, badRequest("InvalidSymbol", "unsupported market")
	}
	amount, err := money.FromString(req.Amount)
	if err != nil || !amount.IsPositive() {
		return nil, badRequest("AmountTooLow", "amount must be a positive decimal")
	}
	price := decimal.Zero
	if exec == entities.ExecutionLimit || exec == entities.ExecutionStopLimit {
		price, err = money.FromString(req.Price)
		if err != nil || !price.IsPositive() {
			return nil, badRequest("InvalidOrderPrice", "price must be a positive decimal for limit orders")
		}
	}
	stopPrice := decimal.Zero
	if exec == entities.ExecutionStopMarket || exec == entities.ExecutionStopLimit {
		stopPrice, err = money.FromString(req.StopPrice)
		if err != nil || !stopPrice.IsPositive() {
			return nil, badRequest("InvalidOrderPrice", "stopPrice must be a positive decimal for stop orders")
		}
	}

	order := &entities.Order{
		UserID:        req.UserID,
		ClientOrderID: req.ClientOrderID,
		Type:          req.Type,
		Execution:     exec,
		SrcCurrency:   market.Base,
		DstCurrency:   market.Quote,
		Price:         price,
		StopPrice:     stopPrice,
		Amount:        amount,
		Status:        entities.StatusActive,
		TotalOrderPrice: func() decimal.Decimal {
			if price.IsPositive() {
				return price.Mul(amount)
			}
			return decimal.Zero
		}(),
	}

	// Reserve balance for orders that can rest (limit / stop). Market orders are
	// checked-and-settled inline during matching.
	if exec != entities.ExecutionMarket {
		if perr := s.reserve(ctx, order, market); perr != nil {
			return nil, perr
		}
	}

	if err := s.store.Orders().Create(ctx, order); err != nil {
		// best-effort release if reservation happened
		if exec != entities.ExecutionMarket {
			_ = s.release(ctx, order, market, order.Amount)
		}
		return nil, badRequest("OrderCreateFailed", err.Error())
	}

	switch exec {
	case entities.ExecutionMarket:
		s.executeMarket(ctx, order, market)
	case entities.ExecutionLimit:
		s.executeLimit(ctx, order, market)
	case entities.ExecutionStopMarket, entities.ExecutionStopLimit:
		// Rests until the stop triggers (handled by the sweeper). Reservation held.
	}
	return order, nil
}

// reserveRef is the price used to block quote for a resting buy order.
func reserveRef(o *entities.Order) decimal.Decimal {
	if o.Execution == entities.ExecutionStopMarket {
		return o.StopPrice
	}
	return o.Price
}

// reserve blocks funds for a resting order (quote for buys, base for sells).
func (s *Service) reserve(ctx context.Context, o *entities.Order, m symbols.Market) *Error {
	if o.Type == entities.SideBuy {
		need := reserveRef(o).Mul(o.Amount)
		if _, err := s.store.Wallets().Apply(ctx, repos.WalletMutation{
			UserID: o.UserID, Currency: m.Quote, BlockedDelta: need,
			Type: entities.TxnReserve, Description: "reserve buy order",
		}); err != nil {
			return badRequest("OverValueOrder", "insufficient balance")
		}
		return nil
	}
	if _, err := s.store.Wallets().Apply(ctx, repos.WalletMutation{
		UserID: o.UserID, Currency: m.Base, BlockedDelta: o.Amount,
		Type: entities.TxnReserve, Description: "reserve sell order",
	}); err != nil {
		return badRequest("OverValueOrder", "insufficient balance")
	}
	return nil
}

// release unblocks reserved funds for `amount` of base (sell) or amount*ref quote (buy).
func (s *Service) release(ctx context.Context, o *entities.Order, m symbols.Market, baseAmount decimal.Decimal) error {
	if baseAmount.LessThanOrEqual(decimal.Zero) {
		return nil
	}
	if o.Type == entities.SideBuy {
		_, err := s.store.Wallets().Apply(ctx, repos.WalletMutation{
			UserID: o.UserID, Currency: m.Quote, BlockedDelta: reserveRef(o).Mul(baseAmount).Neg(),
			Type: entities.TxnRelease, Description: "release order",
		})
		return err
	}
	_, err := s.store.Wallets().Apply(ctx, repos.WalletMutation{
		UserID: o.UserID, Currency: m.Base, BlockedDelta: baseAmount.Neg(),
		Type: entities.TxnRelease, Description: "release order",
	})
	return err
}

// executeMarket fills a market order against the book (or schedules a fallback
// fill when there is no live liquidity).
func (s *Service) executeMarket(ctx context.Context, o *entities.Order, m symbols.Market) {
	res := s.engine.Match(m, o.Type, true, decimal.Zero, o.Unmatched())
	if res.Filled.IsZero() {
		s.scheduleFallback(o, m)
		return
	}
	s.settle(ctx, o, m, res, false)
	// Market orders do not rest; whatever filled is final.
	s.finalize(ctx, o, m, true)
}

// executeLimit fills the crossable portion; any remainder rests Active.
func (s *Service) executeLimit(ctx context.Context, o *entities.Order, m symbols.Market) {
	res := s.engine.Match(m, o.Type, false, o.Price, o.Unmatched())
	if !res.Filled.IsZero() {
		s.settle(ctx, o, m, res, true)
	}
	s.finalize(ctx, o, m, false)
}

// settle applies balances, persists trades and updates the order's fill fields.
// atLimitPrice=true fills at the order's limit price; otherwise at the book VWAP.
func (s *Service) settle(ctx context.Context, o *entities.Order, m symbols.Market, res matching.Result, atLimitPrice bool) {
	filled := res.Filled
	quote := res.QuoteTotal
	avg := res.Avg()
	if atLimitPrice {
		avg = o.Price
		quote = o.Price.Mul(filled)
	}
	reserved := o.Execution != entities.ExecutionMarket

	if o.Type == entities.SideBuy {
		feeBase := filled.Mul(s.feeRate)
		// debit quote (from block if reserved), credit base minus fee
		blocked := decimal.Zero
		if reserved {
			blocked = quote.Neg()
		}
		_, _ = s.store.Wallets().Apply(ctx, repos.WalletMutation{
			UserID: o.UserID, Currency: m.Quote, BalanceDelta: quote.Neg(), BlockedDelta: blocked,
			Type: entities.TxnTrade, Description: "buy debit",
		})
		_, _ = s.store.Wallets().Apply(ctx, repos.WalletMutation{
			UserID: o.UserID, Currency: m.Base, BalanceDelta: filled.Sub(feeBase),
			Type: entities.TxnTrade, Description: "buy credit",
		})
		o.Fee = o.Fee.Add(feeBase)
		s.recordTrades(ctx, o, m, res, atLimitPrice, feeBase, m.Base)
	} else {
		feeQuote := quote.Mul(s.feeRate)
		blocked := decimal.Zero
		if reserved {
			blocked = filled.Neg()
		}
		_, _ = s.store.Wallets().Apply(ctx, repos.WalletMutation{
			UserID: o.UserID, Currency: m.Base, BalanceDelta: filled.Neg(), BlockedDelta: blocked,
			Type: entities.TxnTrade, Description: "sell debit",
		})
		_, _ = s.store.Wallets().Apply(ctx, repos.WalletMutation{
			UserID: o.UserID, Currency: m.Quote, BalanceDelta: quote.Sub(feeQuote),
			Type: entities.TxnTrade, Description: "sell credit",
		})
		o.Fee = o.Fee.Add(feeQuote)
		s.recordTrades(ctx, o, m, res, atLimitPrice, feeQuote, m.Quote)
	}

	// Update fill aggregates (recompute VWAP across all fills so far).
	prevQuote := o.TotalPrice
	o.MatchedAmount = o.MatchedAmount.Add(filled)
	o.TotalPrice = prevQuote.Add(quote)
	if o.MatchedAmount.IsPositive() {
		o.AveragePrice = o.TotalPrice.Div(o.MatchedAmount)
	}
	_ = avg
}

func (s *Service) recordTrades(ctx context.Context, o *entities.Order, m symbols.Market, res matching.Result, atLimitPrice bool, totalFee decimal.Decimal, feeCcy string) {
	for _, f := range res.Fills {
		price := f.Price
		if atLimitPrice {
			price = o.Price
		}
		total := price.Mul(f.Amount)
		// Distribute fee proportionally to fill size.
		fee := decimal.Zero
		if res.Filled.IsPositive() {
			fee = totalFee.Mul(f.Amount).Div(res.Filled)
		}
		_ = s.store.Trades().Create(ctx, &entities.Trade{
			OrderID: o.ID, UserID: o.UserID, SrcCurrency: m.Base, DstCurrency: m.Quote,
			Type: o.Type, Price: price, Amount: f.Amount, Total: total,
			Fee: fee, FeeCurrency: feeCcy, IsMaker: false,
		})
	}
}

// finalize sets terminal status and releases any leftover reservation.
func (s *Service) finalize(ctx context.Context, o *entities.Order, m symbols.Market, market bool) {
	unmatched := o.Unmatched()
	done := unmatched.LessThanOrEqual(decimal.Zero) || market
	if done {
		if !market && unmatched.IsPositive() {
			// market order left an unfilled remainder (thin book): release its block
			_ = s.release(ctx, o, m, unmatched)
		}
		o.Status = entities.StatusDone
		o.Partial = o.MatchedAmount.IsPositive() && o.MatchedAmount.LessThan(o.Amount)
	} else {
		o.Status = entities.StatusActive
		o.Partial = o.MatchedAmount.IsPositive()
	}
	_ = s.store.Orders().Update(ctx, o)
}

// scheduleFallback fills a market order after fallbackDelay at the last trade
// price (or configured fallback price), preserving the old stub's laptop
// behaviour when there is no live book.
func (s *Service) scheduleFallback(o *entities.Order, m symbols.Market) {
	orderID := o.ID
	time.AfterFunc(s.fallbackDelay, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		ctx := context.Background()
		cur, err := s.store.Orders().Get(ctx, orderID)
		if err != nil || cur.Status != entities.StatusActive {
			return
		}
		ref := s.fallbackPrice
		if b, ok := s.md.GetBook(m.Dash()); ok && b.LastTradePrice != "" {
			ref = money.MustFromString(b.LastTradePrice)
		}
		fillQty := cur.Unmatched()
		res := matching.Result{
			Fills:      []matching.Fill{{Price: ref, Amount: fillQty}},
			Filled:     fillQty,
			QuoteTotal: ref.Mul(fillQty),
		}
		s.settle(ctx, cur, m, res, false)
		s.finalize(ctx, cur, m, true)
		s.logger.Info("fallback fill", zap.Int64("order", orderID), zap.String("price", money.String(ref)))
	})
}

// GetOrder returns an order if it belongs to userID.
func (s *Service) GetOrder(ctx context.Context, userID, id int64) (*entities.Order, error) {
	o, err := s.store.Orders().Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if o.UserID != userID {
		return nil, repos.ErrNotFound
	}
	return o, nil
}

// ListOrders lists a user's orders.
func (s *Service) ListOrders(ctx context.Context, f repos.OrderFilter) ([]*entities.Order, error) {
	return s.store.Orders().List(ctx, f)
}

// ListTrades lists a user's trades.
func (s *Service) ListTrades(ctx context.Context, f repos.TradeFilter) ([]*entities.Trade, error) {
	return s.store.Trades().List(ctx, f)
}

// Cancel cancels an active order and releases its remaining reservation.
func (s *Service) Cancel(ctx context.Context, userID, id int64) (*entities.Order, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o, err := s.store.Orders().Get(ctx, id)
	if err != nil || o.UserID != userID {
		return nil, &Error{Code: "OrderNotFound", Message: "order not found", HTTP: 404}
	}
	if o.Status == entities.StatusDone {
		return nil, badRequest("OrderAlreadyDone", "order already done")
	}
	if o.Status == entities.StatusCanceled {
		return o, nil
	}
	m, _ := symbols.FromCurrencies(o.SrcCurrency, o.DstCurrency)
	_ = s.release(ctx, o, m, o.Unmatched())
	o.Status = entities.StatusCanceled
	_ = s.store.Orders().Update(ctx, o)
	return o, nil
}

// MassCancel cancels all active orders for a user, optionally filtered by market.
func (s *Service) MassCancel(ctx context.Context, userID int64, src, dst string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := repos.OrderFilter{UserID: userID, OnlyOpen: true}
	if src != "" {
		f.SrcCurrency = symbols.NormalizeCurrency(src)
	}
	if dst != "" {
		f.DstCurrency = symbols.NormalizeCurrency(dst)
	}
	orders, err := s.store.Orders().List(ctx, f)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, o := range orders {
		m, _ := symbols.FromCurrencies(o.SrcCurrency, o.DstCurrency)
		_ = s.release(ctx, o, m, o.Unmatched())
		o.Status = entities.StatusCanceled
		if err := s.store.Orders().Update(ctx, o); err == nil {
			n++
		}
	}
	return n, nil
}
