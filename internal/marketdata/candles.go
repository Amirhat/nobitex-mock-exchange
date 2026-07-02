package marketdata

import (
	"sort"

	"nobitex-exchange/internal/domain/money"
)

// Candle is one OHLCV bar. Prices are already in the endpoint's unit (Toman for
// rial markets — the OHLCV exception to the 10x rule).
type Candle struct {
	Time   int64 // bucket start, unix seconds
	Open   float64
	High   float64
	Low    float64
	Close  float64
	Volume float64
}

// Candles synthesises OHLCV bars from observed trades within [fromSec, toSec] at
// the given resolution (seconds). For rial markets prices are divided by 10 to
// yield Toman, matching real Nobitex UDF history. Returns nil when there is no
// trade data in range (caller emits {"s":"no_data"}).
func (s *Store) Candles(marketKey string, resSec, fromSec, toSec int64, rial bool) []Candle {
	if resSec <= 0 {
		return nil
	}
	s.mu.RLock()
	st, ok := s.symbols[marketKey]
	var trades []Trade
	if ok {
		trades = append(trades, st.trades...)
	}
	s.mu.RUnlock()
	if !ok || len(trades) == 0 {
		return nil
	}

	type agg struct {
		open, high, low, close, vol float64
		set                         bool
	}
	buckets := map[int64]*agg{}
	var order []int64

	for _, t := range trades {
		sec := t.Time / 1000
		if sec < fromSec || sec > toSec {
			continue
		}
		price := money.MustFromString(t.Price)
		if rial {
			price = money.RialsToToman(price)
		}
		p, _ := price.Float64()
		v, _ := money.MustFromString(t.Volume).Float64()

		bucket := (sec / resSec) * resSec
		a, exists := buckets[bucket]
		if !exists {
			a = &agg{}
			buckets[bucket] = a
			order = append(order, bucket)
		}
		if !a.set {
			a.open, a.high, a.low = p, p, p
			a.set = true
		}
		if p > a.high {
			a.high = p
		}
		if p < a.low {
			a.low = p
		}
		a.close = p
		a.vol += v
	}
	if len(order) == 0 {
		return nil
	}
	// Trades usually arrive chronologically, but an out-of-order print would
	// otherwise yield a non-monotonic time axis (TradingView rejects that).
	sort.Slice(order, func(i, j int) bool { return order[i] < order[j] })
	out := make([]Candle, 0, len(order))
	for _, b := range order {
		a := buckets[b]
		out = append(out, Candle{Time: b, Open: a.open, High: a.high, Low: a.low, Close: a.close, Volume: a.vol})
	}
	return out
}
