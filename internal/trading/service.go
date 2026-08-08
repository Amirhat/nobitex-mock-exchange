// Package trading orchestrates the spot order lifecycle: validation, balance
// reservation/settlement (with fees), matching against the live book, persistence
// of orders/trades, and a background sweeper that fills resting limit orders,
// triggers stop orders, and performs fallback fills for market orders when no
// live liquidity exists.
//
// A single mutex serialises all order processing, which — together with the
// atomic wallet mutations — keeps balances consistent without distributed
// transactions.
//
// Settlement is strictly gated: the debit leg is applied first and any failure
// aborts the fill (no credit, no trade records, no aggregate updates). Market
// orders — which never reserve — are balance-prechecked against the book cost
// before the order is accepted, so insufficient balance surfaces as the real
// Nobitex `OverValueOrder` rejection.
//
// Fee model (real Nobitex): the fee is taken from the asset the trader RECEIVES
// — buy fills pay fee in the base (src) asset, sell fills pay fee in the quote
// (dst) asset. The rate is configurable (default 0.25%).
//
// Limit orders fill at their limit price; market orders fill at the book VWAP.
// `Order.Execution` is immutable; a fired stop is tracked via the persisted
// `Triggered` flag so the wire `execution` field keeps reporting what the
// client placed.
package trading

import (
	"context"
	"errors"
	"sync"
	"time"

	"nobitex-exchange/internal/config"
	"nobitex-exchange/internal/domain/entities"
	"nobitex-exchange/internal/domain/money"
	"nobitex-exchange/internal/domain/symbols"
	"nobitex-exchange/internal/marketdata"
	"nobitex-exchange/internal/matching"
	"nobitex-exchange/internal/repos"
	"nobitex-exchange/internal/testctl"

	"github.com/shopspring/decimal"
	"go.uber.org/zap"
)

// storeOpTimeout bounds every store round trip made while holding the trading
// mutex, so a stalled backend cannot wedge the whole trading API.
const storeOpTimeout = 15 * time.Second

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

	// directives is nil unless ENABLE_TEST_CONTROL was set at boot. A nil
	// registry's Take() always returns false, so every line below the check is
	// unreachable in a normal process — that is what makes this safe to ship.
	directives *testctl.Registry

	mu sync.Mutex
}

// New builds the trading service.
func New(store repos.Store, md *marketdata.Store, cfg *config.Config, logger *zap.Logger) *Service {
	return NewWithDirectives(store, md, cfg, logger, nil)
}

// NewWithDirectives builds the trading service with an optional test-control
// registry. Callers that are not the test-control wiring pass nil (or use New).
func NewWithDirectives(store repos.Store, md *marketdata.Store, cfg *config.Config, logger *zap.Logger, directives *testctl.Registry) *Service {
	return &Service{
		store:         store,
		md:            md,
		engine:        matching.New(md),
		feeRate:       cfg.Fees.TakerRate(),
		fallbackDelay: cfg.Market.FallbackFillDelay,
		matchInterval: cfg.Market.MatchInterval,
		fallbackPrice: cfg.Market.FallbackPriceDecimal(),
		directives:    directives,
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

func internalError(msg string) *Error {
	return &Error{Code: "InternalError", Message: msg, HTTP: 500}
}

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

// opCtx returns a bounded context for store operations.
func opCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), storeOpTimeout)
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
	amount, err := money.ParsePositiveWire(req.Amount)
	if err != nil {
		return nil, badRequest("AmountTooLow", "amount must be a positive decimal")
	}
	price := decimal.Zero
	if exec == entities.ExecutionLimit || exec == entities.ExecutionStopLimit {
		price, err = money.ParsePositiveWire(req.Price)
		if err != nil {
			return nil, badRequest("InvalidOrderPrice", "price must be a positive decimal for limit orders")
		}
	}
	stopPrice := decimal.Zero
	if exec == entities.ExecutionStopMarket || exec == entities.ExecutionStopLimit {
		stopPrice, err = money.ParsePositiveWire(req.StopPrice)
		if err != nil {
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
	}
	// Ordered notional for display: limit price when present, else the stop
	// reference for stop-market orders.
	switch {
	case price.IsPositive():
		order.TotalOrderPrice = price.Mul(amount)
	case exec == entities.ExecutionStopMarket:
		order.TotalOrderPrice = stopPrice.Mul(amount)
	}

	// Test-control directive, if one is armed for this pair. `directives` is nil
	// in every process not started with ENABLE_TEST_CONTROL, so Take() returns
	// false and the order proceeds down the untouched path below.
	if d, armed := s.directives.Take(market.Dash()); armed {
		switch d.Behaviour {
		case testctl.BehaviourReject:
			// The venue's normal rejection shape — the same error the mock
			// already returns when it refuses a placement.
			return nil, badRequest("OverValueOrder", "insufficient balance")
		case testctl.BehaviourPartial:
			return s.placePartialThenCancel(ctx, order, market, d.Fraction)
		}
	}

	if exec == entities.ExecutionMarket {
		// Market orders never reserve: pre-check the balance against the book
		// cost so insufficient funds surface as the real OverValueOrder.
		res := s.engine.Match(market, order.Type, true, decimal.Zero, amount)
		if perr := s.precheckMarketBalance(ctx, order, market, res); perr != nil {
			return nil, perr
		}
		if err := s.store.Orders().Create(ctx, order); err != nil {
			return nil, internalError(err.Error())
		}
		if res.Filled.IsPositive() {
			if err := s.settle(ctx, order, market, res, false); err != nil {
				s.cancelAfterFailedFill(ctx, order, market, err)
				return nil, badRequest("OverValueOrder", "insufficient balance")
			}
			s.finalize(ctx, order, market, true)
		}
		// No liquidity: leave Active; the sweeper fills (book or fallback).
		return order, nil
	}

	// Resting-capable orders (limit / stop) reserve funds up front.
	if perr := s.reserve(ctx, order, market); perr != nil {
		return nil, perr
	}
	if err := s.store.Orders().Create(ctx, order); err != nil {
		if rerr := s.release(ctx, order, market, order.Amount); rerr != nil {
			s.logger.Error("release after failed create", zap.Error(rerr))
		}
		return nil, internalError(err.Error())
	}
	if exec == entities.ExecutionLimit {
		s.executeLimit(ctx, order, market)
	}
	// Stop orders rest until the sweeper triggers them.
	return order, nil
}

// placePartialThenCancel is the `partial` directive: fill `fraction` of the
// requested amount at a real price, settle it with real balances/fees/trades,
// and then leave the order terminal-CANCELLED still carrying that fill.
//
// That combination — a CANCELLED order with filled_amount > 0 — is the shape the
// desk's three copies of the inventory aggregate disagreed about (D7-04/D10-03),
// and it is otherwise unreachable on demand.
//
// It deliberately does NOT reserve. The order is terminal before this function
// returns, so a reservation could only be taken and immediately released; the
// settle path handles the un-reserved case (market orders take it every time).
func (s *Service) placePartialThenCancel(ctx context.Context, o *entities.Order, m symbols.Market, fraction decimal.Decimal) (*entities.Order, *Error) {
	// The reservation branches in settle/release key off the EXECUTION type, and
	// this path never reserves. Anything that would reserve is refused rather
	// than silently mis-accounted.
	if o.HasReservation() {
		return nil, badRequest("InvalidOrderType",
			"the partial directive applies to market-executing orders only")
	}

	price := s.referencePrice(m)
	if !price.IsPositive() {
		return nil, badRequest("MarketClosed", "no reference price for a directed partial fill")
	}
	qty := o.Amount.Mul(fraction)
	if !qty.IsPositive() {
		return nil, badRequest("AmountTooLow", "directed partial fraction rounds to zero")
	}

	if err := s.store.Orders().Create(ctx, o); err != nil {
		return nil, internalError(err.Error())
	}
	res := matching.Result{
		Fills:      []matching.Fill{{Price: price, Amount: qty}},
		Filled:     qty,
		QuoteTotal: price.Mul(qty),
	}
	if err := s.settle(ctx, o, m, res, false); err != nil {
		// Same treatment as any other uncoverable fill: cancel with nothing filled.
		s.cancelAfterFailedFill(ctx, o, m, err)
		return nil, badRequest("OverValueOrder", "insufficient balance")
	}
	o.Status = entities.StatusCanceled
	o.Partial = o.MatchedAmount.IsPositive() && o.MatchedAmount.LessThan(o.Amount)
	if err := s.store.Orders().Update(ctx, o); err != nil {
		s.logger.Error("CRITICAL: persist directed partial failed",
			zap.Int64("order", o.ID), zap.Error(err))
		return nil, internalError(err.Error())
	}
	s.logger.Warn("test-control: directed partial-then-cancel",
		zap.Int64("order", o.ID), zap.String("pair", m.Dash()),
		zap.String("filled", money.String(o.MatchedAmount)),
		zap.String("requested", money.String(o.Amount)))
	return o, nil
}

// referencePrice is the book's last trade price, falling back to the configured
// placeholder — the same discovery fallbackFill uses, so a directed partial
// fills at the price an undirected one would have.
func (s *Service) referencePrice(m symbols.Market) decimal.Decimal {
	if b, ok := s.md.GetBook(m.Dash()); ok && b.LastTradePrice != "" {
		if p := money.MustFromString(b.LastTradePrice); p.IsPositive() {
			return p
		}
	}
	return s.fallbackPrice
}

// precheckMarketBalance verifies the user can pay for a market order before it
// is accepted. Buys are checked against the matched book cost (unknowable
// otherwise); sells require the full order amount available, like real Nobitex.
func (s *Service) precheckMarketBalance(ctx context.Context, o *entities.Order, m symbols.Market, res matching.Result) *Error {
	if o.Type == entities.SideSell {
		w, err := s.store.Wallets().GetOrCreate(ctx, o.UserID, m.Base)
		if err != nil {
			return internalError(err.Error())
		}
		if w.Active().LessThan(o.Amount) {
			return badRequest("OverValueOrder", "insufficient balance")
		}
		return nil
	}
	if res.Filled.IsPositive() {
		w, err := s.store.Wallets().GetOrCreate(ctx, o.UserID, m.Quote)
		if err != nil {
			return internalError(err.Error())
		}
		if w.Active().LessThan(res.QuoteTotal) {
			return badRequest("OverValueOrder", "insufficient balance")
		}
	}
	// Zero-fill buy (no book): cost unknown; checked again at fallback time.
	return nil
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
	currency, delta := m.Base, o.Amount
	if o.Type == entities.SideBuy {
		currency, delta = m.Quote, reserveRef(o).Mul(o.Amount)
	}
	if _, err := s.store.Wallets().Apply(ctx, repos.WalletMutation{
		UserID: o.UserID, Currency: currency, BlockedDelta: delta,
		Type: entities.TxnReserve, Description: "reserve order",
	}); err != nil {
		if errors.Is(err, repos.ErrInsufficientBalance) {
			return badRequest("OverValueOrder", "insufficient balance")
		}
		return internalError(err.Error())
	}
	return nil
}

// release unblocks reserved funds for `baseAmount` of the order. It is a no-op
// for orders that hold no reservation (market orders; triggered stop-markets).
func (s *Service) release(ctx context.Context, o *entities.Order, m symbols.Market, baseAmount decimal.Decimal) error {
	if !o.HasReservation() || baseAmount.LessThanOrEqual(decimal.Zero) {
		return nil
	}
	currency, delta := m.Base, baseAmount
	if o.Type == entities.SideBuy {
		currency, delta = m.Quote, reserveRef(o).Mul(baseAmount)
		if delta.LessThanOrEqual(decimal.Zero) {
			return nil
		}
	}
	_, err := s.store.Wallets().Apply(ctx, repos.WalletMutation{
		UserID: o.UserID, Currency: currency, BlockedDelta: delta.Neg(),
		Type: entities.TxnRelease, Description: "release order",
	})
	return err
}

// executeLimit fills the crossable portion of a limit-behaving order; any
// remainder rests Active for the sweeper.
func (s *Service) executeLimit(ctx context.Context, o *entities.Order, m symbols.Market) {
	res := s.engine.Match(m, o.Type, false, o.Price, o.Unmatched())
	if res.Filled.IsPositive() {
		if err := s.settle(ctx, o, m, res, true); err != nil {
			// Reserved orders cannot fail the debit on balance grounds; this is
			// a backend fault. Leave the order Active for a later sweep.
			s.logger.Error("limit settle failed", zap.Int64("order", o.ID), zap.Error(err))
			return
		}
	}
	s.finalize(ctx, o, m, false)
}

// executeMarketFill fills a market-behaving order against the current book.
// Returns true when the order reached a terminal state.
func (s *Service) executeMarketFill(ctx context.Context, o *entities.Order, m symbols.Market) bool {
	res := s.engine.Match(m, o.Type, true, decimal.Zero, o.Unmatched())
	if !res.Filled.IsPositive() {
		return false
	}
	if err := s.settle(ctx, o, m, res, false); err != nil {
		s.cancelAfterFailedFill(ctx, o, m, err)
		return true
	}
	s.finalize(ctx, o, m, true)
	return true
}

// fallbackFill fills a market-behaving order at the last trade price (or the
// configured placeholder) when no book liquidity has appeared. With no usable
// reference price, or an uncovered debit, the order is canceled.
func (s *Service) fallbackFill(ctx context.Context, o *entities.Order, m symbols.Market) {
	ref := s.fallbackPrice
	if b, ok := s.md.GetBook(m.Dash()); ok && b.LastTradePrice != "" {
		if p := money.MustFromString(b.LastTradePrice); p.IsPositive() {
			ref = p
		}
	}
	if !ref.IsPositive() {
		s.cancelAfterFailedFill(ctx, o, m, errors.New("no reference price for fallback fill"))
		return
	}
	fillQty := o.Unmatched()
	res := matching.Result{
		Fills:      []matching.Fill{{Price: ref, Amount: fillQty}},
		Filled:     fillQty,
		QuoteTotal: ref.Mul(fillQty),
	}
	if err := s.settle(ctx, o, m, res, false); err != nil {
		s.cancelAfterFailedFill(ctx, o, m, err)
		return
	}
	s.finalize(ctx, o, m, true)
	s.logger.Info("fallback fill", zap.Int64("order", o.ID), zap.String("price", money.String(ref)))
}

// cancelAfterFailedFill releases any reservation and cancels the order.
func (s *Service) cancelAfterFailedFill(ctx context.Context, o *entities.Order, m symbols.Market, cause error) {
	s.logger.Warn("fill aborted, canceling order", zap.Int64("order", o.ID), zap.Error(cause))
	if err := s.release(ctx, o, m, o.Unmatched()); err != nil {
		s.logger.Error("release on aborted fill", zap.Int64("order", o.ID), zap.Error(err))
	}
	o.Status = entities.StatusCanceled
	if err := s.store.Orders().Update(ctx, o); err != nil {
		s.logger.Error("persist canceled order", zap.Int64("order", o.ID), zap.Error(err))
	}
}

// settle applies balances, persists trades and updates the order's fill fields.
// atLimitPrice=true fills at the order's limit price (consuming the exact
// reservation); otherwise at the book prices/VWAP.
//
// The debit leg gates everything: if it fails, settle returns the error with NO
// side effects. A credit-leg failure after a successful debit (backend fault
// mid-settlement) is logged loudly and settlement continues, so the order
// finalizes and the sweeper cannot double-debit by retrying.
func (s *Service) settle(ctx context.Context, o *entities.Order, m symbols.Market, res matching.Result, atLimitPrice bool) error {
	filled := res.Filled
	quote := res.QuoteTotal
	if atLimitPrice {
		quote = o.Price.Mul(filled)
	}
	reserved := o.HasReservation()

	var feeAmount decimal.Decimal
	var feeCurrency string

	if o.Type == entities.SideBuy {
		feeAmount = filled.Mul(s.feeRate) // fee from received base
		feeCurrency = m.Base
		blocked := decimal.Zero
		if reserved {
			blocked = quote.Neg()
		}
		if _, err := s.store.Wallets().Apply(ctx, repos.WalletMutation{
			UserID: o.UserID, Currency: m.Quote, BalanceDelta: quote.Neg(), BlockedDelta: blocked,
			Type: entities.TxnTrade, Description: "buy debit",
		}); err != nil {
			return err
		}
		if _, err := s.store.Wallets().Apply(ctx, repos.WalletMutation{
			UserID: o.UserID, Currency: m.Base, BalanceDelta: filled.Sub(feeAmount),
			Type: entities.TxnTrade, Description: "buy credit",
		}); err != nil {
			s.logger.Error("CRITICAL: buy credit failed after debit — balances inconsistent",
				zap.Int64("order", o.ID), zap.Error(err))
		}
	} else {
		feeAmount = quote.Mul(s.feeRate) // fee from received quote
		feeCurrency = m.Quote
		blocked := decimal.Zero
		if reserved {
			blocked = filled.Neg()
		}
		if _, err := s.store.Wallets().Apply(ctx, repos.WalletMutation{
			UserID: o.UserID, Currency: m.Base, BalanceDelta: filled.Neg(), BlockedDelta: blocked,
			Type: entities.TxnTrade, Description: "sell debit",
		}); err != nil {
			return err
		}
		if _, err := s.store.Wallets().Apply(ctx, repos.WalletMutation{
			UserID: o.UserID, Currency: m.Quote, BalanceDelta: quote.Sub(feeAmount),
			Type: entities.TxnTrade, Description: "sell credit",
		}); err != nil {
			s.logger.Error("CRITICAL: sell credit failed after debit — balances inconsistent",
				zap.Int64("order", o.ID), zap.Error(err))
		}
	}

	o.Fee = o.Fee.Add(feeAmount)
	s.recordTrades(ctx, o, m, res, atLimitPrice, feeAmount, feeCurrency)

	o.MatchedAmount = o.MatchedAmount.Add(filled)
	o.TotalPrice = o.TotalPrice.Add(quote)
	if o.MatchedAmount.IsPositive() {
		o.AveragePrice = o.TotalPrice.Div(o.MatchedAmount)
	}
	return nil
}

// recordTrades persists one trade row per fill, distributing the fee
// proportionally with the rounding remainder assigned to the last fill so the
// per-trade fees sum exactly to the order fee delta.
func (s *Service) recordTrades(ctx context.Context, o *entities.Order, m symbols.Market, res matching.Result, atLimitPrice bool, totalFee decimal.Decimal, feeCcy string) {
	assigned := decimal.Zero
	for i, f := range res.Fills {
		price := f.Price
		if atLimitPrice {
			price = o.Price
		}
		var fee decimal.Decimal
		if i == len(res.Fills)-1 {
			fee = totalFee.Sub(assigned)
		} else if res.Filled.IsPositive() {
			fee = totalFee.Mul(f.Amount).Div(res.Filled)
			assigned = assigned.Add(fee)
		}
		if err := s.store.Trades().Create(ctx, &entities.Trade{
			OrderID: o.ID, UserID: o.UserID, SrcCurrency: m.Base, DstCurrency: m.Quote,
			Type: o.Type, Price: price, Amount: f.Amount, Total: price.Mul(f.Amount),
			Fee: fee, FeeCurrency: feeCcy, IsMaker: false,
		}); err != nil {
			s.logger.Error("persist trade", zap.Int64("order", o.ID), zap.Error(err))
		}
	}
}

// finalize sets terminal status. Market-behaving orders never rest once they
// have traded: whatever filled is final (partial=true when short).
func (s *Service) finalize(ctx context.Context, o *entities.Order, m symbols.Market, marketLike bool) {
	unmatched := o.Unmatched()
	if unmatched.LessThanOrEqual(decimal.Zero) || marketLike {
		if marketLike && unmatched.IsPositive() {
			if err := s.release(ctx, o, m, unmatched); err != nil {
				s.logger.Error("release market remainder", zap.Int64("order", o.ID), zap.Error(err))
			}
		}
		o.Status = entities.StatusDone
		o.Partial = o.MatchedAmount.IsPositive() && o.MatchedAmount.LessThan(o.Amount)
	} else {
		o.Status = entities.StatusActive
		o.Partial = o.MatchedAmount.IsPositive()
	}
	if err := s.store.Orders().Update(ctx, o); err != nil {
		// An unpersisted fill would be re-settled by the sweeper (double debit)
		// for limit orders; surface loudly.
		s.logger.Error("CRITICAL: persist order after settlement failed",
			zap.Int64("order", o.ID), zap.Error(err))
	}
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
	if errors.Is(err, repos.ErrNotFound) {
		return nil, &Error{Code: "OrderNotFound", Message: "order not found", HTTP: 404}
	}
	if err != nil {
		return nil, internalError(err.Error())
	}
	if o.UserID != userID {
		return nil, &Error{Code: "OrderNotFound", Message: "order not found", HTTP: 404}
	}
	if o.Status == entities.StatusDone {
		return nil, badRequest("OrderAlreadyDone", "order already done")
	}
	if o.Status == entities.StatusCanceled {
		return o, nil
	}
	m, _ := symbols.FromCurrencies(o.SrcCurrency, o.DstCurrency)
	if err := s.release(ctx, o, m, o.Unmatched()); err != nil {
		s.logger.Error("release on cancel", zap.Int64("order", o.ID), zap.Error(err))
	}
	o.Status = entities.StatusCanceled
	if err := s.store.Orders().Update(ctx, o); err != nil {
		return nil, internalError(err.Error())
	}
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
		if err := s.release(ctx, o, m, o.Unmatched()); err != nil {
			s.logger.Error("release on mass-cancel", zap.Int64("order", o.ID), zap.Error(err))
			continue
		}
		o.Status = entities.StatusCanceled
		if err := s.store.Orders().Update(ctx, o); err == nil {
			n++
		} else {
			s.logger.Error("persist mass-cancel", zap.Int64("order", o.ID), zap.Error(err))
		}
	}
	return n, nil
}
