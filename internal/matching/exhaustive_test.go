package matching

import (
	"testing"
	"time"

	"nobitex-exchange/internal/domain/entities"
	"nobitex-exchange/internal/domain/symbols"
	"nobitex-exchange/internal/marketdata"

	"github.com/shopspring/decimal"
)

func mkt() symbols.Market { m, _ := symbols.FromCurrencies("btc", "rls"); return m }

func TestAvg(t *testing.T) {
	if !(Result{}).Avg().IsZero() {
		t.Error("Avg of empty should be 0")
	}
	r := Result{Filled: d("0.5"), QuoteTotal: d("50")}
	if !r.Avg().Equal(d("100")) {
		t.Errorf("Avg = %s, want 100", r.Avg())
	}
}

func TestMatch_NoBook(t *testing.T) {
	e := New(marketdata.New())
	res := e.Match(mkt(), entities.SideBuy, true, decimal.Zero, d("1"))
	if !res.Filled.IsZero() || len(res.Fills) != 0 {
		t.Errorf("no book should yield empty result: %+v", res)
	}
	// Book() on a missing market
	if _, ok := e.Book(mkt()); ok {
		t.Error("Book should be absent")
	}
}

func TestMatch_BuyWalksAsks_SellWalksBids(t *testing.T) {
	s := marketdata.New()
	// Wire prices are Toman; the store converts to rials (x10): asks 100/110,
	// bids 95/90.
	s.ApplyOrderbook("BTC-IRT",
		[][2]string{{"10", "0.5"}, {"11", "1"}},
		[][2]string{{"9.5", "0.4"}, {"9", "1"}},
		time.Now().UnixNano())
	e := New(s)
	if _, ok := e.Book(mkt()); !ok {
		t.Fatal("Book should exist")
	}
	// market buy 0.7 -> 0.5@100 + 0.2@110
	buy := e.Match(mkt(), entities.SideBuy, true, decimal.Zero, d("0.7"))
	if !buy.Filled.Equal(d("0.7")) || !buy.QuoteTotal.Equal(d("72")) || len(buy.Fills) != 2 {
		t.Errorf("buy: %+v", buy)
	}
	// market sell 0.6 -> 0.4@95 + 0.2@90
	sell := e.Match(mkt(), entities.SideSell, true, decimal.Zero, d("0.6"))
	if !sell.Filled.Equal(d("0.6")) || !sell.QuoteTotal.Equal(d("56")) {
		t.Errorf("sell: %+v", sell)
	}
}

func TestMatch_LimitCrossingBreaks(t *testing.T) {
	s := marketdata.New()
	// Wire prices are Toman; the store converts to rials (x10): asks 100/110,
	// bids 95/90.
	s.ApplyOrderbook("BTC-IRT",
		[][2]string{{"10", "1"}, {"11", "1"}},
		[][2]string{{"9.5", "1"}, {"9", "1"}},
		time.Now().UnixNano())
	e := New(s)
	// limit buy @105: takes 100 level, breaks at 110 (>105)
	buy := e.Match(mkt(), entities.SideBuy, false, d("105"), d("5"))
	if !buy.Filled.Equal(d("1")) {
		t.Errorf("limit buy filled = %s, want 1", buy.Filled)
	}
	// limit buy @99: best ask 100 > 99, no fill (break on first)
	if r := e.Match(mkt(), entities.SideBuy, false, d("99"), d("5")); !r.Filled.IsZero() {
		t.Errorf("uncrossable buy filled = %s", r.Filled)
	}
	// limit sell @92: takes 95, breaks at 90 (<92)
	sell := e.Match(mkt(), entities.SideSell, false, d("92"), d("5"))
	if !sell.Filled.Equal(d("1")) {
		t.Errorf("limit sell filled = %s, want 1", sell.Filled)
	}
	// limit sell @96: best bid 95 < 96, no fill
	if r := e.Match(mkt(), entities.SideSell, false, d("96"), d("5")); !r.Filled.IsZero() {
		t.Errorf("uncrossable sell filled = %s", r.Filled)
	}
}

func TestMatch_RemainingExhausted(t *testing.T) {
	s := marketdata.New()
	s.ApplyOrderbook("BTC-IRT", [][2]string{{"100", "10"}}, [][2]string{{"90", "10"}}, time.Now().UnixNano())
	e := New(s)
	// amount 1 fully filled at first level; loop breaks on remaining<=0 next iter (single level so covered by amount<qty)
	r := e.Match(mkt(), entities.SideBuy, true, decimal.Zero, d("1"))
	if !r.Filled.Equal(d("1")) || len(r.Fills) != 1 {
		t.Errorf("partial-of-level: %+v", r)
	}
}

func TestMatch_RemainingBreakAcrossLevels(t *testing.T) {
	s := marketdata.New()
	// exact fill of first level, second level must be skipped via remaining<=0 break
	s.ApplyOrderbook("BTC-IRT", [][2]string{{"100", "1"}, {"110", "1"}}, nil, time.Now().UnixNano())
	e := New(s)
	r := e.Match(mkt(), entities.SideBuy, true, decimal.Zero, d("1"))
	if !r.Filled.Equal(d("1")) || len(r.Fills) != 1 {
		t.Errorf("exact-first-level: %+v (should not touch second level)", r)
	}
}

func TestMatch_SkipsMalformedLevels(t *testing.T) {
	s := marketdata.New()
	s.ApplyOrderbook("BTC-IRT",
		[][2]string{
			{"notanumber", "1"},   // bad price -> continue
			{"100", "notanumber"}, // bad qty -> continue
			{"100", "0"},          // zero qty -> continue
			{"100", "-1"},         // negative qty -> continue
			{"100", "0.5"},        // the only good level
		}, nil, time.Now().UnixNano())
	e := New(s)
	r := e.Match(mkt(), entities.SideBuy, true, decimal.Zero, d("5"))
	if !r.Filled.Equal(d("0.5")) || len(r.Fills) != 1 {
		t.Errorf("malformed skip: %+v want only the good level", r)
	}
}
