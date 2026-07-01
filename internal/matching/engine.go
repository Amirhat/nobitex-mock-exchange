// Package matching is the pure order-matching core: it walks the live orderbook
// snapshot (from the marketdata store, in rials) and computes fills for an
// incoming order. It performs no balance or persistence side effects — the
// trading service orchestrates those around it.
package matching

import (
	"nobitex-exchange/internal/domain/entities"
	"nobitex-exchange/internal/domain/symbols"
	"nobitex-exchange/internal/marketdata"

	"github.com/shopspring/decimal"
)

// Fill is a single price/quantity execution against a book level.
type Fill struct {
	Price  decimal.Decimal
	Amount decimal.Decimal
}

// Result is the outcome of matching against the current book.
type Result struct {
	Fills      []Fill
	Filled     decimal.Decimal // total base filled
	QuoteTotal decimal.Decimal // total quote spent/received (sum price*amount)
}

// Avg returns the volume-weighted average fill price (zero if nothing filled).
func (r Result) Avg() decimal.Decimal {
	if r.Filled.IsZero() {
		return decimal.Zero
	}
	return r.QuoteTotal.Div(r.Filled)
}

// Engine matches orders against the marketdata book.
type Engine struct {
	store *marketdata.Store
}

// New builds an engine.
func New(store *marketdata.Store) *Engine { return &Engine{store: store} }

// Book exposes the raw book for the trading service (best prices, stop checks).
func (e *Engine) Book(m symbols.Market) (marketdata.Book, bool) {
	return e.store.GetBook(m.Dash())
}

// Match walks the opposite side of the book and fills up to amount.
//
//   - side "buy"  consumes asks (ascending price); a limit stops once ask > limit.
//   - side "sell" consumes bids (descending price); a limit stops once bid < limit.
//
// isMarket ignores the limit price and takes whatever liquidity exists.
func (e *Engine) Match(m symbols.Market, side string, isMarket bool, limitPrice, amount decimal.Decimal) Result {
	book, ok := e.store.GetBook(m.Dash())
	if !ok {
		return Result{Filled: decimal.Zero, QuoteTotal: decimal.Zero}
	}
	levels := book.Asks
	if side == entities.SideSell {
		levels = book.Bids
	}

	res := Result{Filled: decimal.Zero, QuoteTotal: decimal.Zero}
	remaining := amount
	for _, lvl := range levels {
		if remaining.LessThanOrEqual(decimal.Zero) {
			break
		}
		price, err := decimal.NewFromString(lvl[0])
		if err != nil {
			continue
		}
		qty, err := decimal.NewFromString(lvl[1])
		if err != nil || qty.LessThanOrEqual(decimal.Zero) {
			continue
		}
		if !isMarket {
			if side == entities.SideBuy && price.GreaterThan(limitPrice) {
				break
			}
			if side == entities.SideSell && price.LessThan(limitPrice) {
				break
			}
		}
		take := decimal.Min(remaining, qty)
		res.Fills = append(res.Fills, Fill{Price: price, Amount: take})
		res.QuoteTotal = res.QuoteTotal.Add(price.Mul(take))
		res.Filled = res.Filled.Add(take)
		remaining = remaining.Sub(take)
	}
	return res
}
