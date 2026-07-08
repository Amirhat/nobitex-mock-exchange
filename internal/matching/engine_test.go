package matching

import (
	"testing"
	"time"

	"nobitex-exchange/internal/domain/entities"
	"nobitex-exchange/internal/domain/symbols"
	"nobitex-exchange/internal/marketdata"

	"github.com/shopspring/decimal"
)

func seed() (*marketdata.Store, symbols.Market) {
	s := marketdata.New()
	// Wire prices are Toman; the store converts to rials (x10): asks
	// 103300000000/103400000000 rls, bids 103000000000/102900000000 rls.
	s.ApplyOrderbook("BTC-IRT",
		[][2]string{{"10330000000", "0.5"}, {"10340000000", "1.0"}}, // asks
		[][2]string{{"10300000000", "0.4"}, {"10290000000", "0.6"}}, // bids
		time.Now().UnixNano())
	m, _ := symbols.FromCurrencies("btc", "rls")
	return s, m
}

func d(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func TestMarketBuyWalksAsks(t *testing.T) {
	s, m := seed()
	e := New(s)
	// Buy 0.7 -> 0.5 @ 103300000000 + 0.2 @ 103400000000
	res := e.Match(m, entities.SideBuy, true, decimal.Zero, d("0.7"))
	if !res.Filled.Equal(d("0.7")) {
		t.Fatalf("filled = %s, want 0.7", res.Filled)
	}
	wantQuote := d("0.5").Mul(d("103300000000")).Add(d("0.2").Mul(d("103400000000")))
	if !res.QuoteTotal.Equal(wantQuote) {
		t.Fatalf("quote = %s, want %s", res.QuoteTotal, wantQuote)
	}
	if len(res.Fills) != 2 {
		t.Fatalf("expected 2 fills, got %d", len(res.Fills))
	}
}

func TestLimitBuyDoesNotCross(t *testing.T) {
	s, m := seed()
	e := New(s)
	// Limit buy at 100000000000 < best ask 103300000000 -> no fill.
	res := e.Match(m, entities.SideBuy, false, d("100000000000"), d("1"))
	if !res.Filled.IsZero() {
		t.Fatalf("expected no fill, got %s", res.Filled)
	}
}

func TestSellWalksBids(t *testing.T) {
	s, m := seed()
	e := New(s)
	res := e.Match(m, entities.SideSell, false, d("102900000000"), d("0.5"))
	// 0.4 @ 103000000000 + 0.1 @ 102900000000
	if !res.Filled.Equal(d("0.5")) {
		t.Fatalf("filled = %s, want 0.5", res.Filled)
	}
}
