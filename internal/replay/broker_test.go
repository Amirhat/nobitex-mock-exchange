package replay

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"nobitex-exchange/internal/config"
	"nobitex-exchange/internal/feed"
	"nobitex-exchange/internal/marketdata"

	"go.uber.org/zap"
)

var natsCfg = config.NATSConfig{OrderbookSubject: "ob", TradeSubject: "tr"}

// recorder collects dispatched payloads with receive timestamps.
type recorder struct {
	mu   sync.Mutex
	msgs []recorded
}

type recorded struct {
	data []byte
	at   time.Time
}

func (r *recorder) handler(data []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := append([]byte(nil), data...)
	r.msgs = append(r.msgs, recorded{data: cp, at: time.Now()})
}

func (r *recorder) snapshot() []recorded {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]recorded(nil), r.msgs...)
}

func (r *recorder) waitFor(t *testing.T, n int, timeout time.Duration) []recorded {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if got := r.snapshot(); len(got) >= n {
			return got
		}
		time.Sleep(2 * time.Millisecond)
	}
	got := r.snapshot()
	t.Fatalf("timed out waiting for %d messages, have %d", n, len(got))
	return got
}

func loadOne(t *testing.T, name, content string) []Scenario {
	t.Helper()
	dir := t.TempDir()
	writeScenario(t, dir, name, content)
	scs, err := LoadFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	return scs
}

func startBroker(t *testing.T, scs []Scenario) (*Broker, *recorder, *recorder) {
	t.Helper()
	b := NewBroker(scs, natsCfg, zap.NewNop())
	ob, tr := &recorder{}, &recorder{}
	_ = b.Subscribe("ob", ob.handler)
	_ = b.Subscribe("tr", tr.handler)
	b.Start(context.Background())
	t.Cleanup(b.Close)
	return b, ob, tr
}

// ---- wire fidelity ----

func TestBroker_WireShapes(t *testing.T) {
	scs := loadOne(t, "btc-irt.csv",
		hdr+"0,book,,,,100@1|99@2,101@3\n0,health,down,,,,\n0,trade,sell,100.5,0.25,,\n1000,end,,,,,\n")
	_, ob, tr := startBroker(t, scs)

	obMsgs := ob.waitFor(t, 2, 2*time.Second)
	trMsgs := tr.waitFor(t, 1, 2*time.Second)

	keys := func(data []byte) map[string]json.RawMessage {
		var m map[string]json.RawMessage
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatalf("bad json %s: %v", data, err)
		}
		return m
	}
	// book: exactly {"S","s","a","b","ts"}
	book := keys(obMsgs[0].data)
	for _, k := range []string{"S", "s", "a", "b", "ts"} {
		if _, ok := book[k]; !ok {
			t.Fatalf("book missing %q: %s", k, obMsgs[0].data)
		}
	}
	if len(book) != 5 {
		t.Fatalf("book has extra keys: %s", obMsgs[0].data)
	}
	if string(book["s"]) != `"BTC-IRT"` || string(book["a"]) != `[["101","3"]]` {
		t.Fatalf("book values: %s", obMsgs[0].data)
	}
	// health: exactly {"S","s","h","ts"} — no "a"/"b", that's how feed tells them apart
	health := keys(obMsgs[1].data)
	if _, ok := health["h"]; !ok || len(health) != 4 {
		t.Fatalf("health shape wrong: %s", obMsgs[1].data)
	}
	if string(health["h"]) != "false" {
		t.Fatalf("health value: %s", obMsgs[1].data)
	}
	// trade: exactly {"S","s","t","p","v","ts"}
	trade := keys(trMsgs[0].data)
	if len(trade) != 6 || string(trade["t"]) != `"sell"` || string(trade["p"]) != `"100.5"` || string(trade["v"]) != `"0.25"` {
		t.Fatalf("trade shape wrong: %s", trMsgs[0].data)
	}
	// ts is nanoseconds (sanity: > 2020-01-01 in ns)
	var ts int64
	_ = json.Unmarshal(trade["ts"], &ts)
	if ts < 1_577_836_800_000_000_000 {
		t.Fatalf("ts not nanoseconds: %d", ts)
	}
}

func TestBroker_EmptyBookSidesMarshalAsArrays(t *testing.T) {
	scs := loadOne(t, "btc-irt.csv", hdr+"0,book,,,,,\n1000,end,,,,,\n")
	_, ob, _ := startBroker(t, scs)
	msgs := ob.waitFor(t, 1, 2*time.Second)
	var m map[string]json.RawMessage
	_ = json.Unmarshal(msgs[0].data, &m)
	if string(m["a"]) != "[]" || string(m["b"]) != "[]" {
		t.Fatalf("empty sides must be [] not null: %s", msgs[0].data)
	}
}

// ---- the full chain: replay -> real feed decoder -> marketdata store ----

func TestBroker_ChainThroughFeedAndMarketdata(t *testing.T) {
	// CSV prices are wire-Toman for IRT markets; the store converts to rials
	// (x10), so asserting rial values proves the whole ingestion chain.
	scs := loadOne(t, "btc-irt.csv",
		hdr+"0,book,,,,10300000000@1,10330000000@2\n10,trade,buy,10310000000,0.5,,\n20,health,down,,,,\n5000,end,,,,,\n")
	b := NewBroker(scs, natsCfg, zap.NewNop())
	md := marketdata.New()
	if err := feed.New(b, md, natsCfg, zap.NewNop()).Start(); err != nil {
		t.Fatal(err)
	}
	b.Start(context.Background())
	t.Cleanup(b.Close)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		book, ok := md.GetBook("BTC-IRT")
		trades := md.GetTrades("BTC-IRT", 10)
		if ok && len(trades) > 0 && !book.Healthy {
			if book.Asks[0] != (marketdata.Level{"103300000000", "2"}) || book.Bids[0] != (marketdata.Level{"103000000000", "1"}) {
				t.Fatalf("book wrong: %+v", book)
			}
			if trades[0].Price != "103100000000" || trades[0].Type != "buy" || trades[0].Volume != "0.5" {
				t.Fatalf("trade wrong: %+v", trades[0])
			}
			if book.LastTradePrice != "103100000000" {
				t.Fatalf("lastTradePrice = %s", book.LastTradePrice)
			}
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("marketdata store never reached the expected state")
}

// ---- timing semantics ----

func TestBroker_LoopsForeverInOrder(t *testing.T) {
	// 3 trades at t=0/10/20 with distinguishable amounts, loop = 30ms.
	scs := loadOne(t, "btc-irt.csv",
		hdr+"0,trade,buy,100,1,,\n10,trade,buy,100,2,,\n20,trade,buy,100,3,,\n30,end,,,,,\n")
	_, _, tr := startBroker(t, scs)

	msgs := tr.waitFor(t, 9, 5*time.Second) // >= 3 full loops
	var amounts []string
	for _, m := range msgs[:9] {
		var w struct {
			V string `json:"v"`
		}
		_ = json.Unmarshal(m.data, &w)
		amounts = append(amounts, w.V)
	}
	want := []string{"1", "2", "3", "1", "2", "3", "1", "2", "3"}
	for i := range want {
		if amounts[i] != want[i] {
			t.Fatalf("emission order = %v, want %v", amounts, want)
		}
	}
}

func TestBroker_BurstPreservesFileOrder(t *testing.T) {
	rows := hdr
	for i := 1; i <= 10; i++ {
		rows += "5,trade,buy,100," + string(rune('0'+i%10)) + "1,,\n" // amounts 11,21,...,01
	}
	rows += "1000,end,,,,,\n"
	scs := loadOne(t, "btc-irt.csv", rows)
	_, _, tr := startBroker(t, scs)
	msgs := tr.waitFor(t, 10, 2*time.Second)
	for i := 0; i < 10; i++ {
		var w struct {
			V string `json:"v"`
		}
		_ = json.Unmarshal(msgs[i].data, &w)
		want := string(rune('0'+(i+1)%10)) + "1"
		if w.V != want {
			t.Fatalf("burst order broken at %d: got %s want %s", i, w.V, want)
		}
	}
}

func TestBroker_EndGapIsHonored(t *testing.T) {
	// one event at t=0, loop length 120ms -> consecutive emissions >= ~100ms apart
	scs := loadOne(t, "btc-irt.csv", hdr+"0,trade,buy,100,1,,\n120,end,,,,,\n")
	_, _, tr := startBroker(t, scs)
	msgs := tr.waitFor(t, 3, 5*time.Second)
	for i := 1; i < 3; i++ {
		if gap := msgs[i].at.Sub(msgs[i-1].at); gap < 90*time.Millisecond {
			t.Fatalf("loop gap %d = %v, want >= ~120ms", i, gap)
		}
	}
}

func TestBroker_RelativeSpacing(t *testing.T) {
	// events at t=0 and t=80: within one loop they must be >= ~60ms apart
	scs := loadOne(t, "btc-irt.csv", hdr+"0,trade,buy,100,1,,\n80,trade,buy,100,2,,\n500,end,,,,,\n")
	_, _, tr := startBroker(t, scs)
	msgs := tr.waitFor(t, 2, 2*time.Second)
	if gap := msgs[1].at.Sub(msgs[0].at); gap < 60*time.Millisecond {
		t.Fatalf("intra-loop spacing = %v, want >= ~80ms", gap)
	}
}

// ---- lifecycle ----

func TestBroker_Lifecycle(t *testing.T) {
	scs := loadOne(t, "btc-irt.csv", hdr+"0,trade,buy,100,1,,\n20,end,,,,,\n")
	b := NewBroker(scs, natsCfg, zap.NewNop())
	tr := &recorder{}
	_ = b.Subscribe("tr", tr.handler)

	if b.Connected() {
		t.Error("Connected before Start")
	}
	b.Start(context.Background())
	if !b.Connected() {
		t.Error("not Connected after Start")
	}
	b.Start(context.Background()) // second Start is a no-op, must not double goroutines

	tr.waitFor(t, 1, 2*time.Second)

	done := make(chan struct{})
	go func() { b.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Close did not return promptly")
	}
	if b.Connected() {
		t.Error("Connected after Close")
	}

	// no emissions after Close
	n := len(tr.snapshot())
	time.Sleep(60 * time.Millisecond)
	if got := len(tr.snapshot()); got != n {
		t.Fatalf("events after Close: %d -> %d", n, got)
	}
	b.Close() // idempotent
}

func TestBroker_CloseBeforeStart(t *testing.T) {
	b := NewBroker(nil, natsCfg, zap.NewNop())
	b.Close()
	b.Start(context.Background()) // must be a no-op after Close
	if b.Connected() {
		t.Error("Connected after Close+Start")
	}
}

func TestBroker_ParentContextCancelStopsReplay(t *testing.T) {
	scs := loadOne(t, "btc-irt.csv", hdr+"0,trade,buy,100,1,,\n20,end,,,,,\n")
	b := NewBroker(scs, natsCfg, zap.NewNop())
	tr := &recorder{}
	_ = b.Subscribe("tr", tr.handler)
	ctx, cancel := context.WithCancel(context.Background())
	b.Start(ctx)
	tr.waitFor(t, 1, 2*time.Second)
	cancel()
	time.Sleep(50 * time.Millisecond)
	n := len(tr.snapshot())
	time.Sleep(60 * time.Millisecond)
	if got := len(tr.snapshot()); got != n {
		t.Fatalf("events after ctx cancel: %d -> %d", n, got)
	}
	if b.Connected() {
		t.Error("Connected must be false once ctx cancellation stops the replay goroutines")
	}
	b.Close() // still clean
}

// TestBroker_DispatchSerializedPerSubject pins the NATS delivery contract: one
// async subscription's callback is never invoked concurrently with itself, so
// replay must serialize per subject even with many scenario goroutines
// publishing bursts to the same subject at once.
func TestBroker_DispatchSerializedPerSubject(t *testing.T) {
	dir := t.TempDir()
	rows := hdr
	for i := 0; i < 10; i++ {
		rows += "0,trade,buy,100,1,,\n"
	}
	rows += "5,end,,,,,\n"
	writeScenario(t, dir, "btc-irt.csv", rows)
	writeScenario(t, dir, "eth-irt.csv", rows)
	scs, err := LoadFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	b := NewBroker(scs, natsCfg, zap.NewNop())
	var inFlight atomic.Int32
	var violated atomic.Bool
	_ = b.Subscribe("tr", func([]byte) {
		if inFlight.Add(1) > 1 {
			violated.Store(true)
		}
		time.Sleep(200 * time.Microsecond) // widen the overlap window
		inFlight.Add(-1)
	})
	b.Start(context.Background())
	time.Sleep(150 * time.Millisecond)
	b.Close()
	if violated.Load() {
		t.Fatal("handler invoked concurrently for the same subject")
	}
}

func TestBroker_SubscribeAfterStart(t *testing.T) {
	scs := loadOne(t, "btc-irt.csv", hdr+"0,trade,buy,100,1,,\n20,end,,,,,\n")
	b := NewBroker(scs, natsCfg, zap.NewNop())
	b.Start(context.Background())
	t.Cleanup(b.Close)
	late := &recorder{}
	_ = b.Subscribe("tr", late.handler)
	late.waitFor(t, 1, 2*time.Second) // picks up on a later loop
}

func TestBroker_MultipleScenariosRunConcurrently(t *testing.T) {
	dir := t.TempDir()
	writeScenario(t, dir, "btc-irt.csv", hdr+"0,trade,buy,100,1,,\n50,end,,,,,\n")
	writeScenario(t, dir, "eth-irt.csv", hdr+"0,trade,sell,200,2,,\n50,end,,,,,\n")
	scs, err := LoadFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, _, tr := startBroker(t, scs)
	msgs := tr.waitFor(t, 4, 2*time.Second)
	seen := map[string]bool{}
	for _, m := range msgs {
		var w struct {
			S string `json:"s"`
		}
		_ = json.Unmarshal(m.data, &w)
		seen[w.S] = true
	}
	if !seen["BTC-IRT"] || !seen["ETH-IRT"] {
		t.Fatalf("markets seen: %v", seen)
	}
}

func TestBroker_UnsubscribedSubjectDrops(t *testing.T) {
	// nobody subscribed to "tr": trades vanish like NATS publishes without
	// subscribers, books still flow.
	scs := loadOne(t, "btc-irt.csv", hdr+"0,book,,,,100@1,\n0,trade,buy,100,1,,\n30,end,,,,,\n")
	b := NewBroker(scs, natsCfg, zap.NewNop())
	ob := &recorder{}
	_ = b.Subscribe("ob", ob.handler)
	b.Start(context.Background())
	t.Cleanup(b.Close)
	ob.waitFor(t, 2, 2*time.Second)
}
