package marketdata

import (
	"testing"
	"time"
)

const sym = "BTC-IRT"

func ns(sec int64) int64 { return sec * 1_000_000_000 }

func TestApplyOrderbook_And_Reads(t *testing.T) {
	s := New()
	// unknown symbol is ignored
	s.ApplyOrderbook("NOPE", [][2]string{{"1", "1"}}, nil, ns(1))
	if _, ok := s.GetBook("NOPE"); ok {
		t.Fatal("unknown symbol stored")
	}
	// ticker form ("BTCIRT") resolves to the same canonical key via FromTicker
	s.ApplyOrderbook("ETHIRT", [][2]string{{"5", "1"}}, nil, ns(1))
	if _, ok := s.GetBook("ETH-IRT"); !ok {
		t.Fatal("ticker-form apply not resolved to canonical key")
	}
	// Wire prices are Toman; the store converts to rials (x10): ask 100, bid 90.
	s.ApplyOrderbook(sym, [][2]string{{"10", "0.5"}}, [][2]string{{"9", "0.4"}}, ns(1700000000))
	b, ok := s.GetBook(sym)
	if !ok || b.LastUpdate != 1700000000000 || len(b.Asks) != 1 || len(b.Bids) != 1 {
		t.Fatalf("book = %+v ok=%v", b, ok)
	}
	// GetBook missing
	if _, ok := s.GetBook("XRP-IRT"); ok {
		t.Fatal("missing book returned ok")
	}
	// AllBooks (BTC-IRT + the ETH-IRT ticker-form book above)
	if all := s.AllBooks(); len(all) != 2 {
		t.Fatalf("AllBooks = %d", len(all))
	}
	// clone independence
	b.Asks[0][0] = "999"
	again, _ := s.GetBook(sym)
	if again.Asks[0][0] != "100" {
		t.Fatal("GetBook did not return a copy")
	}
}

func TestApplyHealth(t *testing.T) {
	s := New()
	s.ApplyHealth("NOPE", true, ns(1)) // ignored
	s.ApplyOrderbook(sym, [][2]string{{"100", "1"}}, nil, ns(1))
	s.ApplyHealth(sym, false, ns(2000))
	b, _ := s.GetBook(sym)
	if b.Healthy || b.LastUpdate != 2000000 || len(b.Asks) != 1 {
		t.Fatalf("health update wrong: %+v", b)
	}
}

func TestApplyTrade_StatsAndRing(t *testing.T) {
	s := New()
	s.ApplyTrade("NOPE", "buy", "1", "1", ns(1))       // ignored (unknown)
	s.ApplyTrade(sym, "buy", "notanumber", "1", ns(1)) // ignored (bad price)
	if len(s.GetTrades(sym, 10)) != 0 {
		t.Fatal("bad trades were recorded")
	}
	// three real trades, high/low/latest/volume roll (wire Toman prices are
	// stored x10 as rials: 100, 120, 90)
	s.ApplyTrade(sym, "buy", "10", "1", ns(1000))
	s.ApplyTrade(sym, "sell", "12", "2", ns(1001)) // new high
	s.ApplyTrade(sym, "buy", "9", "1", ns(1002))   // new low
	st, ok := s.GetStats(sym)
	if !ok {
		t.Fatal("no stats")
	}
	if st.DayHigh != "120" || st.DayLow != "90" || st.Latest != "90" || st.DayOpen != "100" {
		t.Fatalf("stats roll wrong: %+v", st)
	}
	// volumeSrc = 1+2+1 = 4 ; volumeDst = 100*1+120*2+90*1 = 430
	if st.VolumeSrc != "4" || st.VolumeDst != "430" {
		t.Fatalf("volumes wrong: src=%s dst=%s", st.VolumeSrc, st.VolumeDst)
	}
	// dayChange = (90-100)/100*100 = -10
	if st.DayChange != "-10" {
		t.Fatalf("dayChange = %s, want -10", st.DayChange)
	}
	// GetTrades newest-first, limit clamps
	trades := s.GetTrades(sym, 2)
	if len(trades) != 2 || trades[0].Price != "90" {
		t.Fatalf("GetTrades = %+v", trades)
	}
	if len(s.GetTrades(sym, 0)) != 3 { // limit<=0 => all
		t.Fatal("limit<=0 should return all")
	}
	if s.GetTrades("ETH-IRT", 5) != nil {
		t.Fatal("missing-symbol trades not nil")
	}
}

func TestGetStats_BookOnlyNoTrades(t *testing.T) {
	s := New()
	// Wire prices are Toman; the store converts to rials (x10): ask 103, bid 101.
	s.ApplyOrderbook(sym, [][2]string{{"10.3", "1"}}, [][2]string{{"10.1", "1"}}, ns(1))
	st, _ := s.GetStats(sym)
	if st.BestSell != "103" || st.BestBuy != "101" {
		t.Fatalf("best px = %s/%s", st.BestSell, st.BestBuy)
	}
	if st.Latest != "0" || st.DayChange != "0" { // no trades yet
		t.Fatalf("no-trade stats: latest=%s change=%s", st.Latest, st.DayChange)
	}
	// empty book: bestSell/bestBuy default 0
	s.ApplyOrderbook("ETH-IRT", nil, nil, ns(1))
	e, _ := s.GetStats("ETH-IRT")
	if e.BestSell != "0" || e.BestBuy != "0" {
		t.Fatalf("empty book best px = %s/%s", e.BestSell, e.BestBuy)
	}
	if _, ok := s.GetStats("XRP-IRT"); ok {
		t.Fatal("missing stats returned ok")
	}
	if len(s.AllStats()) != 2 {
		t.Fatalf("AllStats = %d", len(s.AllStats()))
	}
}

func TestRingBufferTrim(t *testing.T) {
	s := New()
	for i := 0; i < maxTradesPerSymbol+50; i++ {
		s.ApplyTrade(sym, "buy", "100", "1", ns(int64(i)))
	}
	if got := len(s.GetTrades(sym, 100000)); got != maxTradesPerSymbol {
		t.Fatalf("ring buffer = %d, want %d", got, maxTradesPerSymbol)
	}
}

func TestCandles(t *testing.T) {
	s := New()
	// resSec <= 0
	if s.Candles(sym, 0, 0, 100, true) != nil {
		t.Fatal("resSec<=0 should be nil")
	}
	// no trades
	if s.Candles(sym, 60, 0, 100, true) != nil {
		t.Fatal("no-symbol candles should be nil")
	}
	// trades in two 60s buckets; wire Toman prices are stored x10 as rials
	// (1000, 1200, 800, 1100) and rial candle rendering divides back by 10
	s.ApplyTrade(sym, "buy", "100", "1", ns(0))  // bucket 0
	s.ApplyTrade(sym, "buy", "120", "2", ns(20)) // bucket 0 (new high)
	s.ApplyTrade(sym, "buy", "80", "1", ns(40))  // bucket 0 (new low)
	s.ApplyTrade(sym, "buy", "110", "1", ns(90)) // bucket 60
	c := s.Candles(sym, 60, 0, 200, true)
	if len(c) != 2 {
		t.Fatalf("candles = %d, want 2", len(c))
	}
	// bucket 0: o=100 (1000 rls /10) h=120 l=80 c=80 v=4
	b0 := c[0]
	if b0.Open != 100 || b0.High != 120 || b0.Low != 80 || b0.Close != 80 || b0.Volume != 4 {
		t.Fatalf("bucket0 = %+v", b0)
	}
	// monotonic time
	if c[1].Time <= c[0].Time {
		t.Fatalf("candles not time-ordered: %v", c)
	}
	// range filter: nothing in [1000,2000]
	if s.Candles(sym, 60, 1000, 2000, true) != nil {
		t.Fatal("out-of-range candles should be nil")
	}
	// non-rial market: no /10 conversion
	s.ApplyTrade("BTC-USDT", "buy", "50000", "1", ns(0))
	cu := s.Candles("BTC-USDT", 60, 0, 100, false)
	if len(cu) != 1 || cu[0].Close != 50000 {
		t.Fatalf("usdt candle = %+v", cu)
	}
}

func TestCandles_OutOfOrderArrival(t *testing.T) {
	s := New()
	// trades arrive newest-first in time; candle time axis must still be sorted
	s.ApplyTrade(sym, "buy", "100", "1", ns(200))
	s.ApplyTrade(sym, "buy", "100", "1", ns(50))
	c := s.Candles(sym, 60, 0, 300, true)
	for i := 1; i < len(c); i++ {
		if c[i].Time <= c[i-1].Time {
			t.Fatalf("non-monotonic candle times: %v", c)
		}
	}
}

var _ = time.Now
