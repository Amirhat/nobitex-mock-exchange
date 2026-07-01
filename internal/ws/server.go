// Package ws is a best-effort, Centrifugo-style WebSocket server that streams
// public orderbook and trade data — the transport real Nobitex exposes at
// wss://ws.nobitex.ir/connection/websocket.
//
// It is an APPROXIMATION of the Centrifugo protocol (connect/subscribe replies +
// push frames), not a byte-exact reimplementation. routexec's WS path is
// currently disabled, so this exists for manual/dashboard use and future work.
// It runs on its own port (default 9111) because Fiber's fasthttp core does not
// support the hijacking gorilla/websocket needs.
package ws

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"nobitex-exchange/internal/domain/symbols"
	"nobitex-exchange/internal/marketdata"

	"github.com/gorilla/websocket"
	"go.uber.org/zap"
)

var upgrader = websocket.Upgrader{
	CheckOrigin: func(*http.Request) bool { return true },
}

// Server streams market data over WebSocket.
type Server struct {
	store  *marketdata.Store
	addr   string
	logger *zap.Logger
	http   *http.Server
}

// New builds a WS server.
func New(store *marketdata.Store, addr string, logger *zap.Logger) *Server {
	return &Server{store: store, addr: addr, logger: logger.With(zap.String("component", "ws"))}
}

// Start runs the WS HTTP server until ctx is done.
func (s *Server) Start(ctx context.Context) {
	mux := http.NewServeMux()
	mux.HandleFunc("/connection/websocket", s.handle)
	s.http = &http.Server{Addr: s.addr, Handler: mux}
	go func() {
		<-ctx.Done()
		shCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = s.http.Shutdown(shCtx)
	}()
	go func() {
		s.logger.Info("websocket listening", zap.String("addr", s.addr))
		if err := s.http.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			s.logger.Error("websocket server error", zap.Error(err))
		}
	}()
}

// command is a minimal Centrifugo-style client command.
type command struct {
	ID        int              `json:"id"`
	Connect   *json.RawMessage `json:"connect,omitempty"`
	Subscribe *subscribeCmd    `json:"subscribe,omitempty"`
}

type subscribeCmd struct {
	Channel string `json:"channel"`
}

type conn struct {
	ws     *websocket.Conn
	mu     sync.Mutex // serialises writes
	subs   map[string]struct{}
	subsMu sync.Mutex
	lastTS map[string]int64 // last pushed trade time per channel
}

func (s *Server) handle(w http.ResponseWriter, r *http.Request) {
	c, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	cn := &conn{ws: c, subs: map[string]struct{}{}, lastTS: map[string]int64{}}
	defer c.Close()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go s.pushLoop(ctx, cn)

	for {
		_, data, err := c.ReadMessage()
		if err != nil {
			return
		}
		// Centrifugo ping is an empty object; reply empty.
		if len(strings.TrimSpace(string(data))) == 0 || string(data) == "{}" {
			cn.write([]byte("{}"))
			continue
		}
		var cmd command
		if err := json.Unmarshal(data, &cmd); err != nil {
			continue
		}
		switch {
		case cmd.Connect != nil:
			cn.write(mustJSON(map[string]any{
				"id":      cmd.ID,
				"connect": map[string]any{"client": randomID(), "version": "nobitex-mock", "ping": 25},
			}))
		case cmd.Subscribe != nil:
			cn.subsMu.Lock()
			cn.subs[cmd.Subscribe.Channel] = struct{}{}
			cn.subsMu.Unlock()
			cn.write(mustJSON(map[string]any{
				"id":        cmd.ID,
				"subscribe": map[string]any{"recoverable": false, "positioned": false},
			}))
		}
	}
}

func (s *Server) pushLoop(ctx context.Context, cn *conn) {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			cn.subsMu.Lock()
			channels := make([]string, 0, len(cn.subs))
			for ch := range cn.subs {
				channels = append(channels, ch)
			}
			cn.subsMu.Unlock()
			for _, ch := range channels {
				s.pushChannel(cn, ch)
			}
		}
	}
}

func (s *Server) pushChannel(cn *conn, channel string) {
	kind, ticker := parseChannel(channel)
	if ticker == "" {
		return
	}
	m, ok := symbols.FromTicker(ticker)
	if !ok {
		return
	}
	switch kind {
	case "orderbook", "depth":
		if b, ok := s.store.GetBook(m.Dash()); ok {
			s.publish(cn, channel, map[string]any{
				"lastUpdate": b.LastUpdate, "lastTradePrice": b.LastTradePrice,
				"bids": nonNil(b.Bids), "asks": nonNil(b.Asks),
			})
		}
	case "trade", "trades":
		trades := s.store.GetTrades(m.Dash(), 20)
		last := cn.lastTS[channel]
		var newest int64
		// iterate oldest->newest so ordering is natural
		for i := len(trades) - 1; i >= 0; i-- {
			t := trades[i]
			if t.Time <= last {
				continue
			}
			if t.Time > newest {
				newest = t.Time
			}
			s.publish(cn, channel, map[string]any{
				"time": t.Time, "price": t.Price, "volume": t.Volume, "type": t.Type,
			})
		}
		if newest > 0 {
			cn.lastTS[channel] = newest
		}
	}
}

func (s *Server) publish(cn *conn, channel string, data any) {
	cn.write(mustJSON(map[string]any{
		"push": map[string]any{"channel": channel, "pub": map[string]any{"data": data}},
	}))
}

func (c *conn) write(b []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	_ = c.ws.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_ = c.ws.WriteMessage(websocket.TextMessage, b)
}

// parseChannel extracts (kind, ticker) from e.g. "public:orderbook-BTCIRT".
func parseChannel(ch string) (string, string) {
	ch = strings.TrimPrefix(ch, "public:")
	i := strings.IndexByte(ch, '-')
	if i < 0 {
		return "", ""
	}
	return ch[:i], ch[i+1:]
}

func nonNil(l []marketdata.Level) []marketdata.Level {
	if l == nil {
		return []marketdata.Level{}
	}
	return l
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

func randomID() string {
	return time.Now().UTC().Format("20060102150405.000000")
}
