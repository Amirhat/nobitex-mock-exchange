// Package e2e boots the full Fiber app in-memory (no external infra) and drives
// it end-to-end through the HTTP layer, asserting the Nobitex wire shapes,
// complete user journeys, unhappy paths, and concurrent-placement safety.
package e2e

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"nobitex-exchange/internal/auth"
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

type harness struct {
	app *fiber.App
	md  *marketdata.Store
	svc *trading.Service
}

// build wires the full app over an in-memory store. The sweeper is NOT started
// automatically — tests call h.startSweeper() when they want deferred fills and
// stop triggers, so setup fills stay deterministic.
func build(t *testing.T) *harness {
	t.Helper()
	cfg := &config.Config{
		Fees:   config.FeesConfig{Maker: "0.0025", Taker: "0.0025"},
		Market: config.MarketConfig{FallbackFillDelay: time.Hour, MatchInterval: 5 * time.Millisecond, FallbackPrice: "0"},
	}
	store := memory.New()
	md := marketdata.New()
	svc := trading.New(store, md, cfg, zap.NewNop())
	srv := server.New(cfg, zap.NewNop())
	app := srv.App
	authMw := middleware.Auth(store, cfg.Auth)

	health.New().Register(app)
	market.New(md).Register(app)
	internaladmin.New(store).Register(app)
	users.New(store).Register(app, authMw)
	orders.New(svc).Register(app, authMw)
	apikeys.New(store).Register(app, authMw)
	srv.RegisterNotFound() // Django-style HTML 404, same as both mains
	return &harness{app: app, md: md, svc: svc}
}

func (h *harness) startSweeper(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	h.svc.StartSweeper(ctx)
}

// req issues an HTTP request and returns status + parsed JSON body.
func (h *harness) req(t *testing.T, method, target, body string, headers map[string]string) (int, map[string]any) {
	t.Helper()
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	rq, _ := http.NewRequest(method, target, r)
	rq.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		rq.Header.Set(k, v)
	}
	resp, err := h.app.Test(rq, fiber.TestConfig{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return resp.StatusCode, m
}

// account creates a user and returns id, token, and an Ed25519 keypair.
func (h *harness) account(t *testing.T) (int64, string, auth.Keypair) {
	t.Helper()
	_, u := h.req(t, "POST", "/internal/users", `{}`, nil)
	id := int64(u["user"].(map[string]any)["id"].(float64))
	ids := strconv.FormatInt(id, 10)
	_, tk := h.req(t, "POST", "/internal/users/"+ids+"/token", "", nil)
	_, kp := h.req(t, "POST", "/internal/users/"+ids+"/keypair", "", nil)
	return id, tk["token"].(string), auth.Keypair{PublicKey: kp["publicKey"].(string), PrivateKey: kp["privateKey"].(string)}
}

func (h *harness) fund(t *testing.T, id int64, ccy, amount string) {
	t.Helper()
	st, _ := h.req(t, "POST", "/internal/wallets/increase",
		`{"user":`+strconv.FormatInt(id, 10)+`,"currency":"`+ccy+`","amount":"`+amount+`"}`, nil)
	if st != 200 {
		t.Fatalf("fund failed: %d", st)
	}
}

func (h *harness) wallet(t *testing.T, token, ccy string) (bal, blocked, active string) {
	t.Helper()
	_, w := h.req(t, "GET", "/users/wallets/list", "", map[string]string{"Authorization": "Token " + token})
	for _, x := range w["wallets"].([]any) {
		m := x.(map[string]any)
		if m["currency"] == ccy {
			return m["balance"].(string), m["blockedBalance"].(string), m["activeBalance"].(string)
		}
	}
	return "0", "0", "0"
}

// ---- basic flow (also asserts wire shapes) ----

func TestE2E_BasicFlowAndShapes(t *testing.T) {
	h := build(t)
	// Wire prices are Toman; the store converts to rials (x10): ask
	// 103300000000 rls, bid 103000000000 rls, last trade 103100000000 rls.
	h.md.ApplyOrderbook("BTC-IRT", [][2]string{{"10330000000", "1"}}, [][2]string{{"10300000000", "1"}}, time.Now().UnixNano())
	h.md.ApplyTrade("BTC-IRT", "buy", "10310000000", "0.01", time.Now().UnixNano())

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
	if bal, _, _ := h.wallet(t, token, "btc"); bal != "0.0009975" {
		t.Fatalf("btc = %s", bal)
	}
	if bal, _, _ := h.wallet(t, token, "rls"); bal != "99896700000" {
		t.Fatalf("rls = %s", bal)
	}

	// public stats shape
	_, stats := h.req(t, "GET", "/market/stats?srcCurrency=btc&dstCurrency=rls", "", nil)
	s := stats["stats"].(map[string]any)["btc-rls"].(map[string]any)
	if s["bestSell"] != "103300000000" || s["bestBuy"] != "103000000000" {
		t.Fatalf("stats: %v", s)
	}
}

// ---- complex journey: partial fill -> stop trigger -> cancel remainder ----

func TestE2E_ComplexJourney(t *testing.T) {
	h := build(t)
	// thin ask (0.3 @100 rls — Toman wire x10) so a 1.0 limit buy partially
	// fills on placement
	h.md.ApplyOrderbook("BTC-IRT", [][2]string{{"10", "0.3"}}, nil, time.Now().UnixNano())

	id, token, _ := h.account(t)
	h.fund(t, id, "rls", "1000000")
	auth := map[string]string{"Authorization": "Token " + token}

	// 1) resting limit buy 1.0 @100 -> fills 0.3 at limit, rests 0.7 (blocks 70)
	_, res := h.req(t, "POST", "/market/orders/add",
		`{"type":"buy","execution":"limit","srcCurrency":"btc","dstCurrency":"rls","amount":"1","price":"100"}`, auth)
	limitOrder := res["order"].(map[string]any)
	limitID := int64(limitOrder["id"].(float64))
	if limitOrder["status"] != "Active" || limitOrder["partial"] != true || limitOrder["matchedAmount"] != "0.3" {
		t.Fatalf("limit partial fill wrong: %v", limitOrder)
	}
	// move the ask above the limit (110 rls — Toman wire x10) so the resting
	// 0.7 no longer crosses, then start the sweeper (deferred fills / stop
	// triggers).
	h.md.ApplyOrderbook("BTC-IRT", [][2]string{{"11", "0.3"}}, nil, time.Now().UnixNano())
	h.startSweeper(t)

	// balances after the partial fill
	if bal, blk, _ := h.wallet(t, token, "rls"); bal != "999970" || blk != "70" {
		t.Fatalf("rls after limit: bal=%s blk=%s (want 999970/70)", bal, blk)
	}
	if bal, _, _ := h.wallet(t, token, "btc"); bal != "0.29925" {
		t.Fatalf("btc after limit = %s, want 0.29925", bal)
	}

	// 2) stop-market buy 0.1, stop 90 (reserves 9 @ stopPrice)
	_, sres := h.req(t, "POST", "/market/orders/add",
		`{"type":"buy","execution":"stop_market","srcCurrency":"btc","dstCurrency":"rls","amount":"0.1","stopPrice":"90"}`, auth)
	stopID := int64(sres["order"].(map[string]any)["id"].(float64))

	// 3) a trade at 111 rls (Toman wire x10) crosses the stop -> sweeper
	// triggers -> fills 0.1 @ ask 110
	h.md.ApplyTrade("BTC-IRT", "buy", "11.1", "1", time.Now().UnixNano())
	waitStatus(t, h, token, stopID, "Done")

	// triggered stop keeps its placed execution on the wire
	_, sst := h.req(t, "POST", "/market/orders/status", `{"id":`+strconv.FormatInt(stopID, 10)+`}`, auth)
	if e := sst["order"].(map[string]any)["execution"]; e != "StopMarket" {
		t.Fatalf("triggered stop execution mutated to %v", e)
	}

	// 4) cancel the resting limit remainder -> releases the 70 block
	st, _ := h.req(t, "POST", "/market/orders/update-status",
		`{"order":`+strconv.FormatInt(limitID, 10)+`,"status":"canceled"}`, auth)
	if st != 200 {
		t.Fatalf("cancel: %d", st)
	}

	// final exact balances: rls spent = 30 (limit) + 11 (stop) = 41
	bal, blk, active := h.wallet(t, token, "rls")
	if bal != "999959" || blk != "0" || active != "999959" {
		t.Fatalf("final rls: bal=%s blk=%s active=%s (want 999959/0/999959)", bal, blk, active)
	}
	if bal, _, _ := h.wallet(t, token, "btc"); bal != "0.399" {
		t.Fatalf("final btc = %s, want 0.399", bal)
	}
	// trades: 0.3 (limit) + 0.1 (stop) = 2 trades
	_, tl := h.req(t, "GET", "/market/trades/list", "", auth)
	if n := len(tl["trades"].([]any)); n != 2 {
		t.Fatalf("trades = %d, want 2", n)
	}
}

func waitStatus(t *testing.T, h *harness, token string, id int64, want string) {
	t.Helper()
	auth := map[string]string{"Authorization": "Token " + token}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		_, r := h.req(t, "POST", "/market/orders/status", `{"id":`+strconv.FormatInt(id, 10)+`}`, auth)
		if o, ok := r["order"].(map[string]any); ok && o["status"] == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("order %d never reached %s", id, want)
}

// ---- unhappy paths ----

func TestE2E_UnhappyPaths(t *testing.T) {
	h := build(t)
	h.md.ApplyOrderbook("BTC-IRT", [][2]string{{"100", "1000"}}, nil, time.Now().UnixNano())
	id, token, kp := h.account(t)
	auth := map[string]string{"Authorization": "Token " + token}

	// unauthenticated -> 401 with the exact Persian detail
	st, r := h.req(t, "GET", "/users/wallets/list", "", nil)
	if st != 401 || r["detail"] != "اطلاعات برای اعتبارسنجی ارسال نشده است." {
		t.Fatalf("unauth: %d %v", st, r)
	}
	// bad token -> 401
	if st, _ := h.req(t, "GET", "/users/wallets/list", "", map[string]string{"Authorization": "Token deadbeef"}); st != 401 {
		t.Fatalf("bad token = %d", st)
	}

	// tampered Ed25519 signature -> 401
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	sig, _ := auth2Sign(kp.PrivateKey, ts, "GET", "/users/wallets/list", "")
	good := map[string]string{"Nobitex-Key": kp.PublicKey, "Nobitex-Timestamp": ts, "Nobitex-Signature": sig}
	if st, _ := h.req(t, "GET", "/users/wallets/list", "", good); st != 200 {
		t.Fatalf("valid signature should pass, got %d", st)
	}
	bad := map[string]string{"Nobitex-Key": kp.PublicKey, "Nobitex-Timestamp": ts, "Nobitex-Signature": sig + "AA"}
	if st, _ := h.req(t, "GET", "/users/wallets/list", "", bad); st != 401 {
		t.Fatalf("tampered signature should 401, got %d", st)
	}
	// unknown key -> 401
	unk := map[string]string{"Nobitex-Key": "unregistered", "Nobitex-Timestamp": ts, "Nobitex-Signature": sig}
	if st, _ := h.req(t, "GET", "/users/wallets/list", "", unk); st != 401 {
		t.Fatalf("unknown key should 401, got %d", st)
	}

	// insufficient funds -> OverValueOrder
	st, r = h.req(t, "POST", "/market/orders/add",
		`{"type":"buy","execution":"market","srcCurrency":"btc","dstCurrency":"rls","amount":"1"}`, auth)
	if st != 400 || r["code"] != "OverValueOrder" {
		t.Fatalf("insufficient: %d %v", st, r)
	}

	// order not found -> 404 OrderNotFound
	st, r = h.req(t, "POST", "/market/orders/status", `{"id":99999}`, auth)
	if st != 404 || r["code"] != "OrderNotFound" {
		t.Fatalf("not found: %d %v", st, r)
	}

	// malformed JSON body -> ParseError (graceful, no panic)
	st, r = h.req(t, "POST", "/market/orders/add", `{not-json`, auth)
	if st != 400 || r["code"] != "ParseError" {
		t.Fatalf("malformed: %d %v", st, r)
	}

	// invalid order type / price
	st, r = h.req(t, "POST", "/market/orders/add",
		`{"type":"buy","execution":"limit","srcCurrency":"btc","dstCurrency":"rls","amount":"1"}`, auth)
	if st != 400 || r["code"] != "InvalidOrderPrice" {
		t.Fatalf("no-price limit: %d %v", st, r)
	}

	// invalid currency on public stats
	st, r = h.req(t, "GET", "/market/stats?srcCurrency=zzz&dstCurrency=rls", "", nil)
	if st != 400 || r["code"] != "InvalidCurrency" {
		t.Fatalf("bad currency: %d %v", st, r)
	}

	// cancel an already-done order -> OrderAlreadyDone
	h.fund(t, id, "rls", "1000000")
	_, done := h.req(t, "POST", "/market/orders/add",
		`{"type":"buy","execution":"market","srcCurrency":"btc","dstCurrency":"rls","amount":"0.001"}`, auth)
	doneID := int64(done["order"].(map[string]any)["id"].(float64))
	st, r = h.req(t, "POST", "/market/orders/update-status",
		`{"order":`+strconv.FormatInt(doneID, 10)+`,"status":"canceled"}`, auth)
	if st != 400 || r["code"] != "OrderAlreadyDone" {
		t.Fatalf("cancel done: %d %v", st, r)
	}

	// unknown route -> HTML 404 (not JSON)
	rq, _ := http.NewRequest("GET", "/no/such/route", nil)
	resp, _ := h.app.Test(rq)
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 404 || !strings.Contains(string(body), "Not Found") {
		t.Fatalf("unknown route: %d %s", resp.StatusCode, body)
	}
}

// auth2Sign wraps the real signer so the test builds byte-identical signatures.
func auth2Sign(seed, ts, method, path, body string) (string, error) {
	n, _ := strconv.ParseInt(ts, 10, 64)
	return auth.Sign(seed, n, method, path, []byte(body))
}

// ---- concurrency / balance conservation ----

func TestE2E_ConcurrentPlacementConservesBalance(t *testing.T) {
	h := build(t)
	// deep book so each market buy of 1 fills fully at 100 rls (cost 100;
	// Toman wire x10)
	h.md.ApplyOrderbook("BTC-IRT", [][2]string{{"10", "1000000"}}, nil, time.Now().UnixNano())
	id, token, _ := h.account(t)
	// fund exactly enough for 5 fills (5*100 = 500), plus 50 leftover
	h.fund(t, id, "rls", "550")
	auth := map[string]string{"Authorization": "Token " + token}

	const goroutines = 24
	var success, overvalue int32
	var wg sync.WaitGroup
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			st, r := h.req(t, "POST", "/market/orders/add",
				`{"type":"buy","execution":"market","srcCurrency":"btc","dstCurrency":"rls","amount":"1"}`, auth)
			if st == 200 {
				atomic.AddInt32(&success, 1)
			} else if r["code"] == "OverValueOrder" {
				atomic.AddInt32(&overvalue, 1)
			}
		}()
	}
	wg.Wait()

	// exactly 5 fills regardless of scheduling (single-writer trading mutex)
	if success != 5 {
		t.Fatalf("successful fills = %d, want 5", success)
	}
	if success+overvalue != goroutines {
		t.Fatalf("accounted %d, want %d", success+overvalue, goroutines)
	}
	// balances conserved: rls 550 - 5*100 = 50 ; btc 5*(1-0.0025) = 4.9875
	if bal, blk, _ := h.wallet(t, token, "rls"); bal != "50" || blk != "0" {
		t.Fatalf("rls = %s blocked=%s, want 50/0", bal, blk)
	}
	if bal, _, _ := h.wallet(t, token, "btc"); bal != "4.9875" {
		t.Fatalf("btc = %s, want 4.9875", bal)
	}
}
