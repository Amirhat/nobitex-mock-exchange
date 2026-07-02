package ws

import (
	"context"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"nobitex-exchange/internal/marketdata"

	"github.com/gorilla/websocket"
	"go.uber.org/zap"
)

// TestMain shortens the timing knobs so keepalive/push paths run in-test.
func TestMain(m *testing.M) {
	pingInterval = 30 * time.Millisecond
	pushInterval = 15 * time.Millisecond
	readTimeout = 2 * time.Second
	writeTimeout = time.Second
	os.Exit(m.Run())
}

// dialWS starts a server on a fresh port and returns a connected client.
func dialWS(t *testing.T, store *marketdata.Store) (*websocket.Conn, context.CancelFunc, string) {
	t.Helper()
	addr := freeAddr(t)
	srv := New(store, addr, zap.NewNop())
	ctx, cancel := context.WithCancel(context.Background())
	srv.Start(ctx)
	// wait for listen
	var c *websocket.Conn
	var err error
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		c, _, err = websocket.DefaultDialer.Dial("ws://"+addr+"/connection/websocket", nil)
		if err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil {
		cancel()
		t.Fatalf("dial: %v", err)
	}
	return c, cancel, addr
}

func freeAddr(t *testing.T) string {
	t.Helper()
	// pick an ephemeral port by binding then closing
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	a := ln.Addr().String()
	_ = ln.Close()
	return a
}

func readUntil(t *testing.T, c *websocket.Conn, sub string, tries int) bool {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	for i := 0; i < tries; i++ {
		_, data, err := c.ReadMessage()
		if err != nil {
			return false
		}
		if strings.Contains(string(data), sub) {
			return true
		}
	}
	return false
}

func TestWS_ConnectReplyAndTradePush(t *testing.T) {
	store := marketdata.New()
	store.ApplyTrade("BTC-IRT", "buy", "103100000000", "0.01", time.Now().UnixNano())
	c, cancel, _ := dialWS(t, store)
	defer cancel()
	defer c.Close()

	_ = c.WriteMessage(websocket.TextMessage, []byte(`{"id":1,"connect":{}}`))
	if !readUntil(t, c, `"connect"`, 5) {
		t.Fatal("no connect reply")
	}
	_ = c.WriteMessage(websocket.TextMessage, []byte(`{"id":2,"subscribe":{"channel":"public:trades-BTCIRT"}}`))
	if !readUntil(t, c, "103100000000", 20) {
		t.Fatal("no trade push")
	}
	// stay subscribed for a few more ticks so the already-pushed trade is skipped
	// (t.Time <= lastTS) rather than re-sent.
	time.Sleep(60 * time.Millisecond)
	_ = c.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
	for i := 0; i < 5; i++ {
		if _, data, err := c.ReadMessage(); err != nil {
			break
		} else if strings.Count(string(data), "103100000000") > 0 && i > 0 {
			t.Fatal("trade re-pushed instead of skipped")
		}
	}
}

func TestWS_UpgradeError(t *testing.T) {
	store := marketdata.New()
	addr := freeAddr(t)
	srv := New(store, addr, zap.NewNop())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv.Start(ctx)
	time.Sleep(150 * time.Millisecond)
	// a plain GET without the WebSocket upgrade headers fails the upgrade
	conn, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, _ = conn.Write([]byte("GET /connection/websocket HTTP/1.1\r\nHost: x\r\n\r\n"))
	buf := make([]byte, 256)
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	_, _ = conn.Read(buf) // upgrade fails; server returns 400 and handler returns
}

func TestWS_EmptyPingEcho(t *testing.T) {
	c, cancel, _ := dialWS(t, marketdata.New())
	defer cancel()
	defer c.Close()
	_ = c.WriteMessage(websocket.TextMessage, []byte(`{}`))
	if !readUntil(t, c, "{}", 5) {
		t.Fatal("empty ping not echoed")
	}
}

func TestWS_MalformedFrameIgnored(t *testing.T) {
	store := marketdata.New()
	store.ApplyOrderbook("BTC-IRT", [][2]string{{"100", "1"}}, nil, time.Now().UnixNano())
	c, cancel, _ := dialWS(t, store)
	defer cancel()
	defer c.Close()
	_ = c.WriteMessage(websocket.TextMessage, []byte(`{garbage`)) // ignored, connection survives
	_ = c.WriteMessage(websocket.TextMessage, []byte(`{"id":9,"subscribe":{"channel":"public:orderbook-BTCIRT"}}`))
	if !readUntil(t, c, "100", 20) {
		t.Fatal("connection did not survive malformed frame")
	}
}

func TestWS_UnknownChannelNoCrash(t *testing.T) {
	c, cancel, _ := dialWS(t, marketdata.New())
	defer cancel()
	defer c.Close()
	_ = c.WriteMessage(websocket.TextMessage, []byte(`{"id":3,"subscribe":{"channel":"public:garbage"}}`))
	if !readUntil(t, c, `"subscribe"`, 5) {
		t.Fatal("no subscribe reply for unknown channel")
	}
	// nothing pushed, no panic; also exercise a channel with a valid kind but bad ticker
	_ = c.WriteMessage(websocket.TextMessage, []byte(`{"id":4,"subscribe":{"channel":"public:orderbook-ZZZZZ"}}`))
	if !readUntil(t, c, `"subscribe"`, 5) {
		t.Fatal("no reply for bad-ticker channel")
	}
	// hold the subscription open for several push ticks so pushChannel runs over
	// the no-dash channel (ticker == "") and the bad-ticker channel (FromTicker fails).
	time.Sleep(60 * time.Millisecond)
}

func TestWS_PingKeepalive(t *testing.T) {
	c, cancel, _ := dialWS(t, marketdata.New())
	defer cancel()
	defer c.Close()
	var pings int32
	c.SetPingHandler(func(string) error { atomic.AddInt32(&pings, 1); return nil })
	// read for a while so control frames are processed; pingInterval=30ms
	_ = c.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	for {
		if _, _, err := c.ReadMessage(); err != nil {
			break
		}
	}
	if atomic.LoadInt32(&pings) == 0 {
		t.Fatal("server never pinged")
	}
}

func TestWS_ShutdownClosesConnections(t *testing.T) {
	c, cancel, _ := dialWS(t, marketdata.New())
	defer c.Close()
	// subscribe so the server tracks an active push loop
	_ = c.WriteMessage(websocket.TextMessage, []byte(`{"id":1,"connect":{}}`))
	readUntil(t, c, "connect", 5)
	cancel() // triggers server shutdown -> force-closes tracked conns
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	// eventually the read fails because the server closed the socket
	for i := 0; i < 50; i++ {
		if _, _, err := c.ReadMessage(); err != nil {
			return
		}
	}
	t.Fatal("connection not closed on shutdown")
}
