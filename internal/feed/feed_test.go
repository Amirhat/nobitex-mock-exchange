package feed

import (
	"testing"

	"nobitex-exchange/internal/config"
	"nobitex-exchange/internal/marketdata"
	"nobitex-exchange/internal/messaging/nats"

	"go.uber.org/zap"
)

func newFeed() (*Feed, *marketdata.Store) {
	store := marketdata.New()
	// noop broker is fine; we call the decode handlers directly.
	f := New(nats.ConnectOrNoop(config.NATSConfig{Enabled: false}, zap.NewNop()), store, config.NATSConfig{}, zap.NewNop())
	return f, store
}

func TestDecodeOrderbookSnapshot(t *testing.T) {
	f, store := newFeed()
	f.onOrderbook([]byte(`{"S":"nobitex_spot","s":"BTC-IRT","a":[["103300000000","0.5"]],"b":[["103000000000","0.4"]],"ts":1782914881000000000}`))
	b, ok := store.GetBook("BTC-IRT")
	// NATS IRT prices are Toman; the store converts to rials (x10).
	if !ok || len(b.Asks) != 1 || b.Asks[0][0] != "1033000000000" || len(b.Bids) != 1 {
		t.Fatalf("orderbook not applied: %+v ok=%v", b, ok)
	}
	if b.LastUpdate != 1782914881000 {
		t.Fatalf("lastUpdate ms = %d, want 1782914881000", b.LastUpdate)
	}
}

func TestDecodeHealthVariant(t *testing.T) {
	f, store := newFeed()
	f.onOrderbook([]byte(`{"S":"nobitex_spot","s":"BTC-IRT","a":[["1","1"]],"b":[["1","1"]],"ts":1}`))
	// health message (has "h", no a/b) must not wipe the book.
	f.onOrderbook([]byte(`{"S":"nobitex_spot","s":"BTC-IRT","h":true,"ts":2}`))
	b, _ := store.GetBook("BTC-IRT")
	if len(b.Asks) != 1 {
		t.Fatalf("health message wiped the book: %+v", b)
	}
}

func TestDecodeTrade(t *testing.T) {
	f, store := newFeed()
	f.onTrade([]byte(`{"S":"nobitex_spot","s":"BTC-IRT","t":"buy","p":"103100000000","v":"0.01","ts":1782914881000000000}`))
	trades := store.GetTrades("BTC-IRT", 10)
	// NATS IRT prices are Toman; the store converts to rials (x10).
	if len(trades) != 1 || trades[0].Price != "1031000000000" || trades[0].Type != "buy" {
		t.Fatalf("trade not applied: %+v", trades)
	}
}
