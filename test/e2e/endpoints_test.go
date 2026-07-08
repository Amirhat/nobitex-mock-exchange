package e2e

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

// raw issues a request and returns status + raw body (for endpoints that don't
// return a JSON object, e.g. udf/search returns an array).
func (h *harness) raw(t *testing.T, method, target string, headers map[string]string) (int, string) {
	t.Helper()
	rq, _ := http.NewRequest(method, target, nil)
	for k, v := range headers {
		rq.Header.Set(k, v)
	}
	resp, err := h.app.Test(rq, fiber.TestConfig{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestE2E_PublicMarketEndpoints(t *testing.T) {
	h := build(t)
	now := time.Now()
	// Wire prices are Toman; the store converts to rials (x10): ask
	// 103300000000 rls, bid 103000000000 rls, last trade 103100000000 rls.
	h.md.ApplyOrderbook("BTC-IRT", [][2]string{{"10330000000", "0.5"}}, [][2]string{{"10300000000", "0.4"}}, now.UnixNano())
	h.md.ApplyTrade("BTC-IRT", "buy", "10310000000", "0.01", now.UnixNano())

	// /market/stats — single, all-markets, invalid src, invalid dst, unsupported
	if st, r := h.req(t, "GET", "/market/stats?srcCurrency=btc&dstCurrency=rls", "", nil); st != 200 || r["stats"] == nil {
		t.Fatalf("stats single: %d %v", st, r)
	}
	if st, r := h.req(t, "GET", "/market/stats", "", nil); st != 200 || r["stats"].(map[string]any)["btc-rls"] == nil {
		t.Fatalf("stats all: %d %v", st, r)
	}
	if st, r := h.req(t, "GET", "/market/stats?srcCurrency=zzz&dstCurrency=rls", "", nil); st != 400 || r["code"] != "InvalidCurrency" {
		t.Fatalf("stats bad src: %d %v", st, r)
	}
	if st, r := h.req(t, "GET", "/market/stats?srcCurrency=btc&dstCurrency=zzz", "", nil); st != 400 || r["code"] != "InvalidCurrency" {
		t.Fatalf("stats bad dst: %d %v", st, r)
	}
	if st, r := h.req(t, "GET", "/market/stats?srcCurrency=rls&dstCurrency=btc", "", nil); st != 400 {
		t.Fatalf("stats unsupported: %d %v", st, r)
	}

	// /v3/orderbook single + all + invalid
	if st, r := h.req(t, "GET", "/v3/orderbook/BTCIRT", "", nil); st != 200 || r["lastTradePrice"] != "103100000000" {
		t.Fatalf("orderbook: %d %v", st, r)
	}
	if st, r := h.req(t, "GET", "/v3/orderbook/all", "", nil); st != 200 || r["BTCIRT"] == nil {
		t.Fatalf("orderbook all: %d %v", st, r)
	}
	if st, _ := h.req(t, "GET", "/v3/orderbook/NOTASYMBOL", "", nil); st != 400 {
		t.Fatalf("orderbook invalid = %d", st)
	}

	// /v2/depth — lastUpdate is a STRING
	if st, r := h.req(t, "GET", "/v2/depth/BTCIRT", "", nil); st != 200 {
		t.Fatalf("depth: %d %v", st, r)
	} else if _, ok := r["lastUpdate"].(string); !ok {
		t.Fatalf("depth lastUpdate must be a string: %v", r["lastUpdate"])
	}
	if st, _ := h.req(t, "GET", "/v2/depth/NOPE", "", nil); st != 400 {
		t.Fatalf("depth invalid = %d", st)
	}

	// /v2/trades
	if st, r := h.req(t, "GET", "/v2/trades/BTCIRT", "", nil); st != 200 || len(r["trades"].([]any)) != 1 {
		t.Fatalf("trades: %d %v", st, r)
	}
	if st, _ := h.req(t, "GET", "/v2/trades/NOPE", "", nil); st != 400 {
		t.Fatalf("trades invalid = %d", st)
	}

	// /market/udf/config (raw JSON, has supported_resolutions)
	if st, body := h.raw(t, "GET", "/market/udf/config", nil); st != 200 || !strings.Contains(body, "supported_resolutions") {
		t.Fatalf("udf config: %d %s", st, body)
	}

	// /market/udf/history — ok (Toman), no_data, invalid symbol, invalid resolution, to=0
	from := strconv.FormatInt(now.Add(-time.Hour).Unix(), 10)
	to := strconv.FormatInt(now.Add(time.Hour).Unix(), 10)
	st, r := h.req(t, "GET", "/market/udf/history?symbol=BTCIRT&resolution=60&from="+from+"&to="+to, "", nil)
	if st != 200 || r["s"] != "ok" {
		t.Fatalf("udf history ok: %d %v", st, r)
	}
	// close is Toman = 103100000000/10 = 10310000000
	if c := r["c"].([]any); c[len(c)-1].(float64) != 10310000000 {
		t.Fatalf("udf toman conversion: %v", c)
	}
	if _, r := h.req(t, "GET", "/market/udf/history?symbol=BTCIRT&resolution=60&from=0&to=100", "", nil); r["s"] != "no_data" {
		t.Fatalf("udf no_data: %v", r)
	}
	if _, r := h.req(t, "GET", "/market/udf/history?symbol=NOPE&resolution=60&from=0&to=100", "", nil); r["s"] != "error" {
		t.Fatalf("udf bad symbol: %v", r)
	}
	if _, r := h.req(t, "GET", "/market/udf/history?symbol=BTCIRT&resolution=bad&from=0&to=100", "", nil); r["s"] != "error" {
		t.Fatalf("udf bad resolution: %v", r)
	}
	if _, r := h.req(t, "GET", "/market/udf/history?symbol=BTCIRT&resolution=60&from=0&to=0", "", nil); r["s"] != "error" {
		t.Fatalf("udf to=0: %v", r)
	}

	// /market/udf/search (array response) — with query and default
	if st, body := h.raw(t, "GET", "/market/udf/search?query=BTC&limit=5", nil); st != 200 || !strings.Contains(body, "BTCIRT") {
		t.Fatalf("udf search: %d %s", st, body)
	}
	var arr []any
	_, body := h.raw(t, "GET", "/market/udf/search", nil)
	if json.Unmarshal([]byte(body), &arr) != nil {
		t.Fatalf("udf search default not an array: %s", body)
	}

	// /market/udf/symbols ok + invalid
	if st, r := h.req(t, "GET", "/market/udf/symbols?symbol=BTCIRT", "", nil); st != 200 || r["ticker"] != "BTCIRT" {
		t.Fatalf("udf symbols: %d %v", st, r)
	}
	if _, r := h.req(t, "GET", "/market/udf/symbols?symbol=NOPE", "", nil); r["s"] != "error" {
		t.Fatalf("udf symbols invalid: %v", r)
	}

	// /v2/options
	if st, r := h.req(t, "GET", "/v2/options", "", nil); st != 200 || r["status"] != "ok" {
		t.Fatalf("options: %d %v", st, r)
	}
}

func TestE2E_UserAndApiKeyEndpoints(t *testing.T) {
	h := build(t)
	id, token, _ := h.account(t)
	h.fund(t, id, "rls", "5000")
	auth := map[string]string{"Authorization": "Token " + token}

	// profile
	if st, r := h.req(t, "GET", "/users/profile", "", auth); st != 200 || r["profile"] == nil {
		t.Fatalf("profile: %d %v", st, r)
	}
	// wallets/balance ok + invalid currency
	if st, r := h.req(t, "POST", "/users/wallets/balance", `{"currency":"rls"}`, auth); st != 200 || r["balance"] != "5000" {
		t.Fatalf("balance: %d %v", st, r)
	}
	if st, r := h.req(t, "POST", "/users/wallets/balance", `{"currency":"zzz"}`, auth); st != 400 || r["code"] != "InvalidCurrency" {
		t.Fatalf("balance bad ccy: %d %v", st, r)
	}
	// transactions list
	if st, r := h.req(t, "GET", "/users/wallets/transactions/list?currency=rls", "", auth); st != 200 || r["transactions"] == nil {
		t.Fatalf("transactions: %d %v", st, r)
	}

	// decrease balance (admin) then verify
	h.req(t, "POST", "/internal/wallets/decrease", `{"user":`+strconv.FormatInt(id, 10)+`,"currency":"rls","amount":"1000"}`, nil)
	if bal, _, _ := h.wallet(t, token, "rls"); bal != "4000" {
		t.Fatalf("after decrease = %s, want 4000", bal)
	}
	// decrease too much -> InsufficientBalance
	if st, r := h.req(t, "POST", "/internal/wallets/decrease", `{"user":`+strconv.FormatInt(id, 10)+`,"currency":"rls","amount":"999999"}`, nil); st != 400 || r["code"] != "InsufficientBalance" {
		t.Fatalf("over-decrease: %d %v", st, r)
	}

	// api-keys: generate, list, delete, delete-missing
	st, r := h.req(t, "POST", "/users/api-keys/generate", `{"label":"bot"}`, auth)
	if st != 200 || r["apiKey"] == nil || r["secretKey"] == nil {
		t.Fatalf("apikey generate: %d %v", st, r)
	}
	_, lr := h.req(t, "GET", "/users/api-keys/list", "", auth)
	keys := lr["apiKeys"].([]any)
	if len(keys) < 1 {
		t.Fatalf("apikey list empty")
	}
	kid := int64(keys[0].(map[string]any)["id"].(float64))
	if st, _ := h.req(t, "POST", "/users/api-keys/delete", `{"id":`+strconv.FormatInt(kid, 10)+`}`, auth); st != 200 {
		t.Fatalf("apikey delete = %d", st)
	}
	if st, r := h.req(t, "POST", "/users/api-keys/delete", `{"id":999999}`, auth); st != 404 || r["code"] != "APIKeyNotFound" {
		t.Fatalf("apikey delete missing: %d %v", st, r)
	}
	if st, r := h.req(t, "POST", "/users/api-keys/delete", `{}`, auth); st != 400 || r["code"] != "InvalidID" {
		t.Fatalf("apikey delete no-id: %d %v", st, r)
	}

	// health endpoints
	if st, _ := h.raw(t, "GET", "/check", nil); st != 200 {
		t.Fatalf("check = %d", st)
	}
	if st, _ := h.raw(t, "GET", "/health/live", nil); st != 200 {
		t.Fatalf("live = %d", st)
	}

	// internal admin unhappy: bad user id / missing user / bad amount
	if st, _ := h.raw(t, "POST", "/internal/users/notanumber/token", nil); st != 400 {
		t.Fatalf("bad user id = %d", st)
	}
	if st, r := h.req(t, "POST", "/internal/users/99999/keypair", "", nil); st != 404 || r["code"] != "UserNotFound" {
		t.Fatalf("keypair missing user: %d %v", st, r)
	}
	if st, r := h.req(t, "POST", "/internal/wallets/increase", `{"user":`+strconv.FormatInt(id, 10)+`,"currency":"rls","amount":"-5"}`, nil); st != 400 || r["code"] != "InvalidAmount" {
		t.Fatalf("bad amount: %d %v", st, r)
	}
}

func TestE2E_OrderListingAndMassCancel(t *testing.T) {
	h := build(t)
	// crossing book so a market order completes (Done); limits below rest (Active)
	h.md.ApplyOrderbook("BTC-IRT", [][2]string{{"100", "1000"}}, nil, time.Now().UnixNano())
	id, token, _ := h.account(t)
	h.fund(t, id, "rls", "10000000")
	auth := map[string]string{"Authorization": "Token " + token}

	// one Done (market), two resting limits (below ask)
	h.req(t, "POST", "/market/orders/add", `{"type":"buy","execution":"market","srcCurrency":"btc","dstCurrency":"rls","amount":"1"}`, auth)
	h.req(t, "POST", "/market/orders/add", `{"type":"buy","execution":"limit","srcCurrency":"btc","dstCurrency":"rls","amount":"1","price":"50"}`, auth)
	h.req(t, "POST", "/market/orders/add", `{"type":"buy","execution":"limit","srcCurrency":"btc","dstCurrency":"rls","amount":"1","price":"51"}`, auth)

	// list all (GET)
	if _, r := h.req(t, "GET", "/market/orders/list", "", auth); len(r["orders"].([]any)) != 3 {
		t.Fatalf("list all = %d, want 3", len(r["orders"].([]any)))
	}
	// status=open (GET query)
	if _, r := h.req(t, "GET", "/market/orders/list?status=open", "", auth); len(r["orders"].([]any)) != 2 {
		t.Fatalf("open = %d, want 2", len(r["orders"].([]any)))
	}
	// status=done (POST body)
	if _, r := h.req(t, "POST", "/market/orders/list", `{"status":"done"}`, auth); len(r["orders"].([]any)) != 1 {
		t.Fatalf("done = %d, want 1", len(r["orders"].([]any)))
	}
	// filter by market via body
	if _, r := h.req(t, "POST", "/market/orders/list", `{"srcCurrency":"btc","dstCurrency":"rls"}`, auth); len(r["orders"].([]any)) != 3 {
		t.Fatalf("market filter = %d, want 3", len(r["orders"].([]any)))
	}

	// trades list (GET + POST filter)
	if _, r := h.req(t, "GET", "/market/trades/list", "", auth); len(r["trades"].([]any)) != 1 {
		t.Fatalf("trades = %d, want 1", len(r["trades"].([]any)))
	}
	if _, r := h.req(t, "POST", "/market/trades/list", `{"srcCurrency":"btc","dstCurrency":"rls"}`, auth); len(r["trades"].([]any)) != 1 {
		t.Fatalf("trades filter = %d", len(r["trades"].([]any)))
	}

	// mass cancel by market -> cancels the 2 resting limits
	if st, r := h.req(t, "POST", "/market/orders/cancel-old", `{"srcCurrency":"btc","dstCurrency":"rls"}`, auth); st != 200 || r["canceledCount"].(float64) != 2 {
		t.Fatalf("mass cancel: %d %v", st, r)
	}
	// status=close now shows the 2 canceled
	if _, r := h.req(t, "GET", "/market/orders/list?status=close", "", auth); len(r["orders"].([]any)) != 2 {
		t.Fatalf("closed = %d, want 2", len(r["orders"].([]any)))
	}
	// invalid cancel status -> InvalidOrderStatus
	if st, r := h.req(t, "POST", "/market/orders/update-status", `{"order":1,"status":"frozen"}`, auth); st != 400 || r["code"] != "InvalidOrderStatus" {
		t.Fatalf("bad cancel status: %d %v", st, r)
	}
}
