package feed

import (
	"errors"
	"testing"

	"nobitex-exchange/internal/config"
	"nobitex-exchange/internal/marketdata"

	"go.uber.org/zap"
)

// fakeBroker captures subscribed handlers so tests can drive the feed, and can
// simulate a connected broker or subscription failures.
type fakeBroker struct {
	handlers  map[string]func([]byte)
	connected bool
	failOn    string
}

func (f *fakeBroker) Subscribe(subject string, h func([]byte)) error {
	if subject == f.failOn {
		return errors.New("subscribe boom")
	}
	if f.handlers == nil {
		f.handlers = map[string]func([]byte){}
	}
	f.handlers[subject] = h
	return nil
}
func (f *fakeBroker) Connected() bool { return f.connected }
func (f *fakeBroker) Close()          {}

var feedCfg = config.NATSConfig{
	OrderbookSubject: "market.orderbook.nobitex_spot",
	TradeSubject:     "market.trade.nobitex_spot",
}

func TestStart_WiresBothSubjects_Connected(t *testing.T) {
	store := marketdata.New()
	fb := &fakeBroker{connected: true}
	f := New(fb, store, feedCfg, zap.NewNop())
	if err := f.Start(); err != nil {
		t.Fatal(err)
	}
	if _, ok := fb.handlers[feedCfg.OrderbookSubject]; !ok {
		t.Fatal("orderbook not subscribed")
	}
	// drive the wired handlers end-to-end
	fb.handlers[feedCfg.OrderbookSubject]([]byte(`{"S":"nobitex_spot","s":"BTC-IRT","a":[["100","1"]],"b":[["90","1"]],"ts":1000000000}`))
	fb.handlers[feedCfg.TradeSubject]([]byte(`{"S":"nobitex_spot","s":"BTC-IRT","t":"buy","p":"95","v":"1","ts":1000000000}`))
	if b, _ := store.GetBook("BTC-IRT"); len(b.Asks) != 1 {
		t.Fatal("orderbook handler not wired")
	}
	if len(store.GetTrades("BTC-IRT", 5)) != 1 {
		t.Fatal("trade handler not wired")
	}
}

func TestStart_OrderbookSubscribeError(t *testing.T) {
	f := New(&fakeBroker{failOn: feedCfg.OrderbookSubject}, marketdata.New(), feedCfg, zap.NewNop())
	if err := f.Start(); err == nil {
		t.Fatal("want orderbook subscribe error")
	}
}

func TestStart_TradeSubscribeError(t *testing.T) {
	f := New(&fakeBroker{failOn: feedCfg.TradeSubject}, marketdata.New(), feedCfg, zap.NewNop())
	if err := f.Start(); err == nil {
		t.Fatal("want trade subscribe error")
	}
}

func TestDecode_MalformedIgnored(t *testing.T) {
	store := marketdata.New()
	f := New(&fakeBroker{}, store, feedCfg, zap.NewNop())
	f.onOrderbook([]byte(`{not json`))
	f.onTrade([]byte(`{not json`))
	f.onOrderbook([]byte(`{"S":"x","s":"UNKNOWN-SYM","a":[["1","1"]],"ts":1}`)) // unknown symbol -> store ignores
	if len(store.AllBooks()) != 0 {
		t.Fatal("malformed/unknown data was stored")
	}
}
