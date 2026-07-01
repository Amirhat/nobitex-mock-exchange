package ws

import (
	"context"
	"strings"
	"testing"
	"time"

	"nobitex-exchange/internal/marketdata"

	"github.com/gorilla/websocket"
	"go.uber.org/zap"
)

func TestWebSocketOrderbookPush(t *testing.T) {
	store := marketdata.New()
	store.ApplyOrderbook("BTC-IRT",
		[][2]string{{"103300000000", "0.5"}},
		[][2]string{{"103000000000", "0.4"}},
		time.Now().UnixNano())

	addr := "127.0.0.1:19112"
	srv := New(store, addr, zap.NewNop())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv.Start(ctx)
	time.Sleep(250 * time.Millisecond)

	c, _, err := websocket.DefaultDialer.Dial("ws://"+addr+"/connection/websocket", nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer c.Close()

	_ = c.WriteMessage(websocket.TextMessage, []byte(`{"id":1,"connect":{}}`))
	_ = c.WriteMessage(websocket.TextMessage, []byte(`{"id":2,"subscribe":{"channel":"public:orderbook-BTCIRT"}}`))

	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	found := false
	for i := 0; i < 12; i++ {
		_, data, err := c.ReadMessage()
		if err != nil {
			break
		}
		if strings.Contains(string(data), "103300000000") && strings.Contains(string(data), "push") {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("did not receive an orderbook push containing the ask price")
	}
}
