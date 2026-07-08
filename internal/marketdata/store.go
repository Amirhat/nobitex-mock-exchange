// Package marketdata holds the in-memory view of the market that powers the
// public endpoints and feeds the matching engine. It is populated by the NATS
// feed (real Nobitex data republished by market-data-collector) and keyed by
// canonical market (symbols.Market.Dash(), e.g. "BTC-IRT").
//
// All prices are stored in the canonical RIALS form (10x Toman). NATS delivers
// IRT-quoted prices in Toman, so ingestion multiplies them by 10; OHLCV
// rendering divides by 10 back to Toman elsewhere.
package marketdata

import (
	"sync"

	"nobitex-exchange/internal/domain/money"
	"nobitex-exchange/internal/domain/symbols"

	"github.com/shopspring/decimal"
)

// Level is a [price, quantity] pair as strings, matching the wire form.
type Level [2]string

// Book is an orderbook snapshot.
type Book struct {
	Bids           []Level
	Asks           []Level
	LastUpdate     int64 // ms epoch
	LastTradePrice string
	Healthy        bool
}

// Trade is a public trade print.
type Trade struct {
	Time   int64 // ms epoch
	Price  string
	Volume string
	Type   string // buy | sell
}

// Stats is the /market/stats view for one market (all strings, rials).
type Stats struct {
	IsClosed  bool
	BestSell  string
	BestBuy   string
	VolumeSrc string
	VolumeDst string
	Latest    string
	Mark      string
	DayLow    string
	DayHigh   string
	DayOpen   string
	DayClose  string
	DayChange string
}

const maxTradesPerSymbol = 2000

type symbolState struct {
	book   Book
	trades []Trade // append order (oldest..newest)

	// rolling day stats (process lifetime approximation)
	dayOpen   decimal.Decimal
	dayHigh   decimal.Decimal
	dayLow    decimal.Decimal
	latest    decimal.Decimal
	volumeSrc decimal.Decimal
	volumeDst decimal.Decimal
	hasTrade  bool
}

// Store is the concurrent market-data store.
type Store struct {
	mu      sync.RWMutex
	symbols map[string]*symbolState // key: canonical Market.Dash()
}

// New builds an empty store.
func New() *Store { return &Store{symbols: map[string]*symbolState{}} }

func (s *Store) state(key string) *symbolState {
	st, ok := s.symbols[key]
	if !ok {
		st = &symbolState{book: Book{Healthy: true}}
		s.symbols[key] = st
	}
	return st
}

// marketFor normalises any symbol form to its canonical Market. ok is false if
// the symbol is not a recognised market.
func marketFor(symbol string) (symbols.Market, bool) {
	if m, ok := symbols.FromDash(symbol); ok {
		return m, true
	}
	return symbols.FromTicker(symbol)
}

// key normalises any symbol form to the canonical dash key. Returns "" if the
// symbol is not a recognised market.
func key(symbol string) string {
	if m, ok := marketFor(symbol); ok {
		return m.Dash()
	}
	return ""
}

// ApplyOrderbook replaces the book for a symbol from a feed snapshot. IRT
// prices arrive in Toman and are converted to canonical rials.
func (s *Store) ApplyOrderbook(symbol string, asks, bids [][2]string, tsNs int64) {
	m, ok := marketFor(symbol)
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.state(m.Dash())
	st.book.Asks = toLevels(asks, m.IsRial())
	st.book.Bids = toLevels(bids, m.IsRial())
	st.book.LastUpdate = tsNs / 1e6
	st.book.Healthy = true
}

// ApplyHealth records a health signal (book unchanged but confirmed fresh).
func (s *Store) ApplyHealth(symbol string, healthy bool, tsNs int64) {
	k := key(symbol)
	if k == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.state(k)
	st.book.Healthy = healthy
	st.book.LastUpdate = tsNs / 1e6
}

// ApplyTrade records a public trade and rolls day stats. IRT prices arrive in
// Toman and are converted to canonical rials.
func (s *Store) ApplyTrade(symbol, side, price, volume string, tsNs int64) {
	m, ok := marketFor(symbol)
	if !ok {
		return
	}
	p, err := money.FromString(price)
	if err != nil {
		return
	}
	if m.IsRial() {
		p = money.TomanToRials(p)
		price = money.String(p)
	}
	v := money.MustFromString(volume)

	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.state(m.Dash())
	ms := tsNs / 1e6
	st.trades = append(st.trades, Trade{Time: ms, Price: price, Volume: volume, Type: side})
	if len(st.trades) > maxTradesPerSymbol {
		st.trades = st.trades[len(st.trades)-maxTradesPerSymbol:]
	}
	st.book.LastTradePrice = price

	if !st.hasTrade {
		st.dayOpen = p
		st.dayHigh = p
		st.dayLow = p
		st.hasTrade = true
	}
	if p.GreaterThan(st.dayHigh) {
		st.dayHigh = p
	}
	if p.LessThan(st.dayLow) {
		st.dayLow = p
	}
	st.latest = p
	st.volumeSrc = st.volumeSrc.Add(v)
	st.volumeDst = st.volumeDst.Add(p.Mul(v))
}

// GetBook returns the book for a market key ("BTC-IRT").
func (s *Store) GetBook(marketKey string) (Book, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st, ok := s.symbols[marketKey]
	if !ok {
		return Book{}, false
	}
	return cloneBook(st.book), true
}

// AllBooks returns every known book keyed by canonical market.
func (s *Store) AllBooks() map[string]Book {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]Book, len(s.symbols))
	for k, st := range s.symbols {
		out[k] = cloneBook(st.book)
	}
	return out
}

// GetTrades returns up to limit most-recent trades (newest first).
func (s *Store) GetTrades(marketKey string, limit int) []Trade {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st, ok := s.symbols[marketKey]
	if !ok {
		return nil
	}
	n := len(st.trades)
	if limit <= 0 || limit > n {
		limit = n
	}
	out := make([]Trade, 0, limit)
	for i := n - 1; i >= n-limit; i-- {
		out = append(out, st.trades[i])
	}
	return out
}

// GetStats returns the synthetic day stats for a market.
func (s *Store) GetStats(marketKey string) (Stats, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st, ok := s.symbols[marketKey]
	if !ok {
		return Stats{}, false
	}
	return st.stats(), true
}

// AllStats returns stats for every known market keyed by canonical market.
func (s *Store) AllStats() map[string]Stats {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]Stats, len(s.symbols))
	for k, st := range s.symbols {
		out[k] = st.stats()
	}
	return out
}

func (st *symbolState) stats() Stats {
	bestSell, bestBuy := "0", "0"
	if len(st.book.Asks) > 0 {
		bestSell = st.book.Asks[0][0]
	}
	if len(st.book.Bids) > 0 {
		bestBuy = st.book.Bids[0][0]
	}
	latest := "0"
	if st.hasTrade {
		latest = money.String(st.latest)
	} else if st.book.LastTradePrice != "" {
		latest = st.book.LastTradePrice
	}
	mark := latest
	dayChange := "0"
	if st.hasTrade && st.dayOpen.IsPositive() {
		change := st.latest.Sub(st.dayOpen).Div(st.dayOpen).Mul(decimal.NewFromInt(100))
		dayChange = change.Round(2).String()
	}
	return Stats{
		IsClosed:  false,
		BestSell:  bestSell,
		BestBuy:   bestBuy,
		VolumeSrc: money.String(st.volumeSrc),
		VolumeDst: money.String(st.volumeDst),
		Latest:    latest,
		Mark:      mark,
		DayLow:    money.String(st.dayLow),
		DayHigh:   money.String(st.dayHigh),
		DayOpen:   money.String(st.dayOpen),
		DayClose:  latest,
		DayChange: dayChange,
	}
}

func toLevels(in [][2]string, rial bool) []Level {
	out := make([]Level, len(in))
	for i, l := range in {
		price := l[0]
		if rial {
			price = tomanToRialsWire(price)
		}
		out[i] = Level{price, l[1]}
	}
	return out
}

// tomanToRialsWire converts a wire Toman price string to rials, leaving
// unparseable values untouched.
func tomanToRialsWire(price string) string {
	d, err := money.FromString(price)
	if err != nil {
		return price
	}
	return money.String(money.TomanToRials(d))
}

func cloneBook(b Book) Book {
	nb := b
	nb.Bids = append([]Level(nil), b.Bids...)
	nb.Asks = append([]Level(nil), b.Asks...)
	return nb
}
