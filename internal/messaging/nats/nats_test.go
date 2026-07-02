package nats

import (
	"os"
	"sync"
	"testing"
	"time"

	"nobitex-exchange/internal/config"

	"go.uber.org/zap"
)

func TestConnectOrNoop_Disabled(t *testing.T) {
	b := ConnectOrNoop(config.NATSConfig{Enabled: false}, zap.NewNop())
	if b.Connected() {
		t.Error("disabled broker should not be connected")
	}
	if err := b.Subscribe("x", func([]byte) {}); err != nil {
		t.Errorf("noop subscribe = %v", err)
	}
	b.Close() // no-op
}

func TestConnectOrNoop_Unreachable(t *testing.T) {
	// enabled but pointing at a dead port -> Connect fails -> noop fallback
	b := ConnectOrNoop(config.NATSConfig{Enabled: true, URL: "nats://127.0.0.1:1"}, zap.NewNop())
	if b.Connected() {
		t.Error("unreachable broker should fall back to noop (not connected)")
	}
}

func TestConnect_Error(t *testing.T) {
	if _, err := Connect(config.NATSConfig{URL: "nats://127.0.0.1:1"}, zap.NewNop()); err == nil {
		t.Fatal("Connect to a dead port should error")
	}
}

// TestConnect_RealRoundTrip exercises the live broker (Subscribe/Connected/Close)
// against a reachable nats-server. Skips when none is available.
func TestConnect_RealRoundTrip(t *testing.T) {
	url := os.Getenv("NOBITEX_NATS_URL")
	if url == "" {
		url = "nats://127.0.0.1:4222"
	}
	b, err := Connect(config.NATSConfig{Enabled: true, URL: url}, zap.NewNop())
	if err != nil {
		t.Skipf("no nats-server at %s: %v", url, err)
	}
	defer b.Close()
	if !b.Connected() {
		t.Fatal("broker not connected")
	}

	var wg sync.WaitGroup
	wg.Add(1)
	var got string
	if err := b.Subscribe("nobitex.test.subject", func(data []byte) {
		got = string(data)
		wg.Done()
	}); err != nil {
		t.Fatal(err)
	}

	// publish via a second connection
	pub, err := Connect(config.NATSConfig{Enabled: true, URL: url}, zap.NewNop())
	if err != nil {
		t.Fatal(err)
	}
	defer pub.Close()
	nb := pub.(*natsBroker)
	if err := nb.nc.Publish("nobitex.test.subject", []byte("hello")); err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
		if got != "hello" {
			t.Fatalf("received %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("subscription did not receive the message")
	}
}
