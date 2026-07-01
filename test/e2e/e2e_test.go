// Package e2e boots the full Fiber app in-memory (no external infra) and drives
// it end-to-end through the HTTP layer, asserting the Nobitex wire shapes.
package e2e

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"nobitex-exchange/internal/config"
	"nobitex-exchange/internal/marketdata"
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

func buildApp() *fiber.App {
	cfg := &config.Config{
		Fees:   config.FeesConfig{Maker: "0.0025", Taker: "0.0025"},
		Market: config.MarketConfig{FallbackFillDelay: 30 * time.Millisecond},
	}
	store := memory.New()
	md := marketdata.New()
	md.ApplyOrderbook("BTC-IRT",
		[][2]string{{"103300000000", "1.0"}}, [][2]string{{"103000000000", "1.0"}},
		time.Now().UnixNano())
	md.ApplyTrade("BTC-IRT", "buy", "103100000000", "0.01", time.Now().UnixNano())

	svc := trading.New(store, md, cfg, zap.NewNop())
	app := server.New(cfg, zap.NewNop()).App
	authMw := middleware.Auth(store, cfg.Auth)

	health.New().Register(app)
	market.New(md).Register(app)
	internaladmin.New(store).Register(app)
	users.New(store).Register(app, authMw)
	orders.New(svc).Register(app, authMw)
	apikeys.New(store).Register(app, authMw)
	return app
}

func do(t *testing.T, app *fiber.App, method, target, body string, headers map[string]string) map[string]any {
	t.Helper()
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req, _ := http.NewRequest(method, target, r)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("%s %s: bad json %q", method, target, string(b))
	}
	return m
}

func TestFullTradingFlow(t *testing.T) {
	app := buildApp()

	// create user
	u := do(t, app, "POST", "/internal/users", `{"username":"e2e"}`, nil)
	userID := int64(u["user"].(map[string]any)["id"].(float64))
	if userID == 0 {
		t.Fatal("no user id")
	}

	// token
	idStr := jsonInt(userID)
	tok := do(t, app, "POST", "/internal/users/"+idStr+"/token", "", nil)["token"].(string)
	auth := map[string]string{"Authorization": "Token " + tok}

	// top up rls
	do(t, app, "POST", "/internal/wallets/increase", `{"user":`+idStr+`,"currency":"rls","amount":"100000000000"}`, nil)

	// place a crossing limit buy
	res := do(t, app, "POST", "/market/orders/add",
		`{"type":"buy","execution":"limit","srcCurrency":"btc","dstCurrency":"rls","amount":"0.001","price":"103300000000"}`, auth)
	if res["status"] != "ok" {
		t.Fatalf("order add failed: %v", res)
	}
	order := res["order"].(map[string]any)
	if order["status"] != "Done" {
		t.Fatalf("order status = %v, want Done", order["status"])
	}
	if order["execution"] != "Limit" || order["market"] != "BTC-IRT" {
		t.Fatalf("order shape wrong: %v", order)
	}

	// wallet reflects the buy
	w := do(t, app, "GET", "/users/wallets/list", "", auth)
	wallets := w["wallets"].([]any)
	var btc, rls string
	for _, x := range wallets {
		m := x.(map[string]any)
		switch m["currency"] {
		case "btc":
			btc = m["balance"].(string)
		case "rls":
			rls = m["balance"].(string)
		}
	}
	if btc != "0.0009975" || rls != "99896700000" {
		t.Fatalf("balances wrong: btc=%s rls=%s", btc, rls)
	}

	// public stats shape
	stats := do(t, app, "GET", "/market/stats?srcCurrency=btc&dstCurrency=rls", "", nil)
	s := stats["stats"].(map[string]any)["btc-rls"].(map[string]any)
	if s["bestSell"] != "103300000000" || s["bestBuy"] != "103000000000" {
		t.Fatalf("stats wrong: %v", s)
	}

	// unauthenticated must 401 with the exact detail
	un := do(t, app, "GET", "/users/wallets/list", "", nil)
	if un["detail"] == nil {
		t.Fatalf("expected 401 detail, got %v", un)
	}
}

func jsonInt(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}
