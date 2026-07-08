package e2e

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"nobitex-exchange/internal/config"
	"nobitex-exchange/internal/feed"
	"nobitex-exchange/internal/marketdata"
	"nobitex-exchange/internal/replay"
	"nobitex-exchange/internal/repos/memory"
	"nobitex-exchange/internal/trading"
	"nobitex-exchange/internal/transport/http/handler/apikeys"
	"nobitex-exchange/internal/transport/http/handler/health"
	"nobitex-exchange/internal/transport/http/handler/internaladmin"
	"nobitex-exchange/internal/transport/http/handler/market"
	"nobitex-exchange/internal/transport/http/handler/orders"
	"nobitex-exchange/internal/transport/http/handler/users"
	"nobitex-exchange/internal/transport/http/middleware"
	"nobitex-exchange/internal/transport/http/server"

	"github.com/gofiber/fiber/v3"
	"go.uber.org/zap"
)

// buildMock wires the app exactly like build(t), except market data comes from
// a CSV replay broker through the real feed decoder — the same composition
// cmd/mock uses. Tests below then assert the same client-visible outcomes as
// the server tests: that is the fidelity contract.
func buildMock(t *testing.T, files map[string]string) *harness {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	scs, err := replay.LoadFolder(dir)
	if err != nil {
		t.Fatal(err)
	}

	cfg := &config.Config{
		Fees:   config.FeesConfig{Maker: "0.0025", Taker: "0.0025"},
		Market: config.MarketConfig{FallbackFillDelay: time.Hour, MatchInterval: 5 * time.Millisecond, FallbackPrice: "0"},
		NATS:   config.NATSConfig{OrderbookSubject: "market.orderbook.nobitex_spot", TradeSubject: "market.trade.nobitex_spot"},
	}
	store := memory.New()
	md := marketdata.New()

	broker := replay.NewBroker(scs, cfg.NATS, zap.NewNop())
	if err := feed.New(broker, md, cfg.NATS, zap.NewNop()).Start(); err != nil {
		t.Fatal(err)
	}
	broker.Start(context.Background())
	t.Cleanup(broker.Close)

	svc := trading.New(store, md, cfg, zap.NewNop())
	srv := server.New(cfg, zap.NewNop())
	authMw := middleware.Auth(store, cfg.Auth)

	health.New().Register(srv.App)
	market.New(md).Register(srv.App)
	internaladmin.New(store).Register(srv.App)
	users.New(store).Register(srv.App, authMw)
	orders.New(svc).Register(srv.App, authMw)
	apikeys.New(store).Register(srv.App, authMw)
	srv.RegisterNotFound()
	return &harness{app: srv.App, md: md, svc: svc}
}

// waitForCSVData blocks until the replayed book and at least one trade have
// landed in the marketdata store.
func (h *harness) waitForCSVData(t *testing.T, market string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if book, ok := h.md.GetBook(market); ok && len(book.Asks) > 0 && book.LastTradePrice != "" {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("CSV data never reached the marketdata store")
}

// CSV prices are wire-Toman (collector convention); the store converts to
// rials (x10): ask 103300000000 rls, bid 103000000000 rls, trade 103100000000.
const mockScenarioBTC = `t_ms,event,side,price,amount,bids,asks
0,book,,,,10300000000@1,10330000000@1
5,trade,buy,10310000000,0.01,,
10000,end,,,,,
`

// TestMockE2E_Parity replays TestE2E_BasicFlowAndShapes against the CSV-fed
// app: same client requests, byte-identical outcomes — except the book and
// trade arrived through CSV replay instead of h.md.Apply* calls.
func TestMockE2E_Parity(t *testing.T) {
	h := buildMock(t, map[string]string{"btc-irt.csv": mockScenarioBTC})
	h.waitForCSVData(t, "BTC-IRT")

	id, token, _ := h.account(t)
	h.fund(t, id, "rls", "100000000000")
	auth := map[string]string{"Authorization": "Token " + token}

	st, res := h.req(t, "POST", "/market/orders/add",
		`{"type":"buy","execution":"limit","srcCurrency":"btc","dstCurrency":"rls","amount":"0.001","price":"103300000000"}`, auth)
	if st != 200 || res["status"] != "ok" {
		t.Fatalf("add: %d %v", st, res)
	}
	o := res["order"].(map[string]any)
	if o["status"] != "Done" || o["execution"] != "Limit" || o["market"] != "BTC-IRT" || o["price"] != "103300000000" {
		t.Fatalf("order shape: %v", o)
	}
	// identical balances to the server-mode test: fee on received base
	if bal, _, _ := h.wallet(t, token, "btc"); bal != "0.0009975" {
		t.Fatalf("btc = %s", bal)
	}
	if bal, _, _ := h.wallet(t, token, "rls"); bal != "99896700000" {
		t.Fatalf("rls = %s", bal)
	}

	// public stats reflect the CSV book and trade
	_, stats := h.req(t, "GET", "/market/stats?srcCurrency=btc&dstCurrency=rls", "", nil)
	s := stats["stats"].(map[string]any)["btc-rls"].(map[string]any)
	if s["bestSell"] != "103300000000" || s["bestBuy"] != "103000000000" || s["latest"] != "103100000000" {
		t.Fatalf("stats: %v", s)
	}
}

func TestMockE2E_MarketSellFillsFromCSVBids(t *testing.T) {
	h := buildMock(t, map[string]string{"btc-irt.csv": mockScenarioBTC})
	h.waitForCSVData(t, "BTC-IRT")

	id, token, _ := h.account(t)
	h.fund(t, id, "btc", "1")
	auth := map[string]string{"Authorization": "Token " + token}

	st, res := h.req(t, "POST", "/market/orders/add",
		`{"type":"sell","execution":"market","srcCurrency":"btc","dstCurrency":"rls","amount":"0.5"}`, auth)
	if st != 200 || res["status"] != "ok" {
		t.Fatalf("add: %d %v", st, res)
	}
	if o := res["order"].(map[string]any); o["status"] != "Done" || o["price"] != "market" {
		t.Fatalf("order: %v", o)
	}
	// 0.5 * 103000000000 = 51500000000; 0.25% fee on received quote
	// = 128750000 -> net 51371250000
	if bal, _, _ := h.wallet(t, token, "rls"); bal != "51371250000" {
		t.Fatalf("rls = %s", bal)
	}
	if bal, _, _ := h.wallet(t, token, "btc"); bal != "0.5" {
		t.Fatalf("btc = %s", bal)
	}
}

func TestMockE2E_PublicSurfaceParity(t *testing.T) {
	h := buildMock(t, map[string]string{"btc-irt.csv": mockScenarioBTC})
	h.waitForCSVData(t, "BTC-IRT")

	// /v2/depth: lastUpdate must be a STRING (Nobitex quirk)
	_, depth := h.req(t, "GET", "/v2/depth/BTCIRT", "", nil)
	if _, isString := depth["lastUpdate"].(string); !isString {
		t.Fatalf("v2/depth lastUpdate must be a string: %T", depth["lastUpdate"])
	}
	if len(depth["asks"].([]any)) == 0 {
		t.Fatal("v2/depth empty asks")
	}

	// UDF history is the ONLY Toman endpoint: candle close = trade price / 10
	now := time.Now().Unix()
	_, udf := h.req(t, "GET",
		"/market/udf/history?symbol=BTCIRT&resolution=1&from=0&to="+strconv.FormatInt(now+120, 10), "", nil)
	if udf["s"] != "ok" {
		t.Fatalf("udf: %v", udf)
	}
	closes := udf["c"].([]any)
	if got := closes[len(closes)-1].(float64); got != 10310000000 {
		t.Fatalf("udf close = %v, want 10310000000 (rials/10)", got)
	}

	// exact Persian 401 detail
	rq, _ := http.NewRequest("GET", "/users/wallets/list", nil)
	resp, err := h.app.Test(rq, fiber.TestConfig{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 401 || !strings.Contains(string(body), "اطلاعات برای اعتبارسنجی ارسال نشده است.") {
		t.Fatalf("401 shape: %d %s", resp.StatusCode, body)
	}

	// unknown routes render the Django-style HTML 404
	rq, _ = http.NewRequest("GET", "/definitely/not/a/route", nil)
	resp, err = h.app.Test(rq, fiber.TestConfig{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 404 || !strings.Contains(strings.ToLower(string(body)), "<html") {
		t.Fatalf("404 shape: %d %s", resp.StatusCode, body)
	}
}
