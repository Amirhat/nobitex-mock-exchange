// Test-control plane (/_test/*) — mount gating and directive semantics.
//
// The property under test that matters most is NEGATIVE: without
// ENABLE_TEST_CONTROL the router is ABSENT, not forbidden. A 403 would tell a
// caller the control plane exists and is one config flag away; a 404 that is
// byte-identical to any other unknown path tells them nothing.
package e2e

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"nobitex-exchange/internal/config"
	"nobitex-exchange/internal/marketdata"
	"nobitex-exchange/internal/repos/memory"
	"nobitex-exchange/internal/testctl"
	"nobitex-exchange/internal/trading"
	"nobitex-exchange/internal/transport/http/handler/health"
	"nobitex-exchange/internal/transport/http/handler/internaladmin"
	"nobitex-exchange/internal/transport/http/handler/market"
	"nobitex-exchange/internal/transport/http/handler/orders"
	testctlhandler "nobitex-exchange/internal/transport/http/handler/testctl"
	"nobitex-exchange/internal/transport/http/handler/users"
	"nobitex-exchange/internal/transport/http/middleware"
	"nobitex-exchange/internal/transport/http/server"

	"github.com/gofiber/fiber/v3"
	"go.uber.org/zap"
)

// buildWithTestControl wires the app EXACTLY as cmd/server and cmd/mock do,
// including the testctl.New() gate, so the mount decision under test is the
// production one rather than a re-implementation of it. (Round 11's D11-03: a
// test that constructs its own subject proves nothing.)
func buildWithTestControl(t *testing.T) *harness {
	t.Helper()
	cfg := &config.Config{
		Fees:   config.FeesConfig{Maker: "0.0025", Taker: "0.0025"},
		Market: config.MarketConfig{FallbackFillDelay: time.Hour, MatchInterval: 5 * time.Millisecond, FallbackPrice: "0"},
	}
	store := memory.New()
	md := marketdata.New()

	directives := testctl.New() // <- the gate; nil unless ENABLE_TEST_CONTROL is set
	svc := trading.NewWithDirectives(store, md, cfg, zap.NewNop(), directives)
	srv := server.New(cfg, zap.NewNop())
	app := srv.App
	authMw := middleware.Auth(store, cfg.Auth)

	health.New().Register(app)
	market.New(md).Register(app)
	internaladmin.New(store).Register(app)
	users.New(store).Register(app, authMw)
	orders.New(svc).Register(app, authMw)
	testctlhandler.New(directives).Register(app)
	srv.RegisterNotFound()

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	svc.StartSweeper(ctx)

	return &harness{app: app, md: md, svc: svc}
}

// seedBook gives BTC-USDT a book and a last trade so orders can fill.
// Wire prices are Toman-scaled by the store for rial markets only; USDT markets
// pass through unchanged.
func (h *harness) seedBook(pair string, ask, last string) {
	now := time.Now().UnixNano()
	h.md.ApplyOrderbook(pair, [][2]string{{ask, "100"}}, [][2]string{{ask, "100"}}, now)
	h.md.ApplyTrade(pair, "buy", last, "0.01", now)
}

// ── the negative test: unmounted without the flag ────────────────────────────

func TestTestControl_UnmountedWithoutFlag(t *testing.T) {
	t.Setenv(testctl.EnvFlag, "") // explicit: no flag

	if testctl.Enabled() {
		t.Fatal("testctl.Enabled() is true with the flag unset")
	}
	if reg := testctl.New(); reg != nil {
		t.Fatal("testctl.New() returned a usable registry with the flag unset")
	}

	h := buildWithTestControl(t)

	// Every /_test route must 404, and must look like any other unknown path:
	// the Django-style HTML the server serves for anything unrouted.
	for _, tc := range []struct{ method, path, body string }{
		{"POST", "/_test/next-order", `{"behaviour":"reject","pair":"BTC-USDT"}`},
		{"POST", "/_test/reset", ``},
		{"GET", "/_test/state", ``},
	} {
		st, body := h.rawWithBody(t, tc.method, tc.path, tc.body)
		if st != http.StatusNotFound {
			t.Fatalf("%s %s = %d, want 404 (a mounted-but-forbidden 403 leaks that the control plane exists)", tc.method, tc.path, st)
		}
		if !strings.Contains(body, "<h1>Not Found</h1>") {
			t.Fatalf("%s %s body = %q, want the same HTML 404 an unknown path gets", tc.method, tc.path, body)
		}
		if strings.Contains(body, "armed") || strings.Contains(body, "behaviour") {
			t.Fatalf("%s %s leaked control-plane vocabulary: %q", tc.method, tc.path, body)
		}
	}

	// And a comparison: an unrelated unknown path answers identically, so
	// /_test is indistinguishable from a path that was never written.
	stUnknown, bodyUnknown := h.rawWithBody(t, "GET", "/definitely-not-a-route", "")
	stTest, bodyTest := h.rawWithBody(t, "GET", "/_test/state", "")
	if stUnknown != stTest || bodyUnknown != bodyTest {
		t.Fatalf("/_test/state (%d) is distinguishable from an unknown path (%d)", stTest, stUnknown)
	}
}

// TestTestControl_NoBehaviourChangeWhenUnarmed pins constraint §3.2: with the
// flag ON but nothing armed, a placement must produce exactly what it produces
// with the flag OFF — same status, same fill, same fee.
func TestTestControl_NoBehaviourChangeWhenUnarmed(t *testing.T) {
	place := func(t *testing.T) (string, string, string) {
		h := buildWithTestControl(t)
		h.seedBook("BTC-USDT", "65010", "65000")
		id, token, _ := h.account(t)
		h.fund(t, id, "usdt", "1000000")
		st, res := h.req(t, "POST", "/market/orders/add",
			`{"type":"buy","execution":"market","srcCurrency":"btc","dstCurrency":"usdt","amount":"0.01"}`,
			map[string]string{"Authorization": "Token " + token})
		if st != 200 {
			t.Fatalf("place: %d %v", st, res)
		}
		o := res["order"].(map[string]any)
		return o["status"].(string), o["matchedAmount"].(string), o["fee"].(string)
	}

	t.Run("flag off", func(t *testing.T) {
		t.Setenv(testctl.EnvFlag, "")
		s, m, f := place(t)
		t.Run("flag on, unarmed", func(t *testing.T) {
			t.Setenv(testctl.EnvFlag, "1")
			s2, m2, f2 := place(t)
			if s != s2 || m != m2 || f != f2 {
				t.Fatalf("armed-flag changed an UNARMED placement: off=(%s,%s,%s) on=(%s,%s,%s)", s, m, f, s2, m2, f2)
			}
			if m == "0" || f == "0" {
				t.Fatalf("the comparison is vacuous — nothing filled (matched=%s fee=%s)", m, f)
			}
		})
	})
}

// ── directive semantics, with the flag on ────────────────────────────────────

func TestTestControl_RejectIsSingleShotAndPerPair(t *testing.T) {
	t.Setenv(testctl.EnvFlag, "1")
	h := buildWithTestControl(t)
	h.seedBook("BTC-USDT", "65010", "65000")
	h.seedBook("ETH-USDT", "3200", "3200")

	id, token, _ := h.account(t)
	h.fund(t, id, "usdt", "1000000")
	auth := map[string]string{"Authorization": "Token " + token}

	// state starts empty
	if _, r := h.req(t, "GET", "/_test/state", "", nil); len(r["armed"].(map[string]any)) != 0 {
		t.Fatalf("state not empty at start: %v", r)
	}

	st, r := h.req(t, "POST", "/_test/next-order", `{"behaviour":"reject","pair":"BTC-USDT"}`, nil)
	if st != 200 || r["status"] != "ok" {
		t.Fatalf("arm: %d %v", st, r)
	}
	if armed := r["armed"].(map[string]any); armed["BTC-USDT"] == nil {
		t.Fatalf("armed readout missing the pair: %v", armed)
	}

	// A DIFFERENT pair is unaffected — directives are per-pair, so a parallel
	// spec on another pair cannot consume this one.
	if st, res := h.req(t, "POST", "/market/orders/add",
		`{"type":"buy","execution":"market","srcCurrency":"eth","dstCurrency":"usdt","amount":"0.01"}`, auth); st != 200 {
		t.Fatalf("ETH order was affected by a BTC directive: %d %v", st, res)
	}

	// The matching pair is rejected, with the venue's normal rejection shape.
	st, res := h.req(t, "POST", "/market/orders/add",
		`{"type":"buy","execution":"market","srcCurrency":"btc","dstCurrency":"usdt","amount":"0.01"}`, auth)
	if st != 400 || res["status"] != "failed" || res["code"] != "OverValueOrder" {
		t.Fatalf("directed reject: %d %v (want a 400 Nobitex failed envelope)", st, res)
	}

	// Single-shot: consumed, so the NEXT order on the same pair fills normally.
	if _, r := h.req(t, "GET", "/_test/state", "", nil); len(r["armed"].(map[string]any)) != 0 {
		t.Fatalf("directive survived its consumption: %v", r["armed"])
	}
	st, res = h.req(t, "POST", "/market/orders/add",
		`{"type":"buy","execution":"market","srcCurrency":"btc","dstCurrency":"usdt","amount":"0.01"}`, auth)
	if st != 200 {
		t.Fatalf("second order after a single-shot reject: %d %v", st, res)
	}
	if o := res["order"].(map[string]any); o["matchedAmount"] != "0.01" {
		t.Fatalf("second order did not fill normally: %v", o)
	}
}

func TestTestControl_PartialThenCancel(t *testing.T) {
	t.Setenv(testctl.EnvFlag, "1")
	h := buildWithTestControl(t)
	h.seedBook("BTC-USDT", "65010", "65000")

	id, token, _ := h.account(t)
	h.fund(t, id, "usdt", "1000000")
	auth := map[string]string{"Authorization": "Token " + token}

	if st, r := h.req(t, "POST", "/_test/next-order",
		`{"behaviour":"partial","fraction":"0.4","pair":"BTC-USDT"}`, nil); st != 200 {
		t.Fatalf("arm partial: %d %v", st, r)
	}

	st, res := h.req(t, "POST", "/market/orders/add",
		`{"type":"buy","execution":"market","srcCurrency":"btc","dstCurrency":"usdt","amount":"0.01"}`, auth)
	if st != 200 {
		t.Fatalf("directed partial placement: %d %v", st, res)
	}
	o := res["order"].(map[string]any)

	// The whole point: TERMINAL-CANCELLED with a real filled amount.
	if o["status"] != "Canceled" {
		t.Fatalf("status = %v, want Canceled", o["status"])
	}
	if o["matchedAmount"] != "0.004" {
		t.Fatalf("matchedAmount = %v, want 0.004 (0.4 x 0.01)", o["matchedAmount"])
	}
	if o["amount"] != "0.01" {
		t.Fatalf("amount = %v, want the REQUESTED 0.01 — a shrunk request is not a partial fill", o["amount"])
	}
	if o["partial"] != true {
		t.Fatalf("partial flag = %v, want true", o["partial"])
	}
	// The fee is real, charged on the received asset (BUY -> base), 25bps.
	if o["fee"] != "0.00001" {
		t.Fatalf("fee = %v, want 0.00001 BTC (0.004 x 0.0025)", o["fee"])
	}

	// And the coin actually moved: 0.004 minus the 0.00001 fee.
	if bal, _, _ := h.wallet(t, token, "btc"); bal != "0.00399" {
		t.Fatalf("btc balance = %s, want 0.00399 — a directed partial must settle for real", bal)
	}

	// Single-shot again.
	if _, r := h.req(t, "GET", "/_test/state", "", nil); len(r["armed"].(map[string]any)) != 0 {
		t.Fatalf("partial directive survived consumption: %v", r["armed"])
	}
}

func TestTestControl_ResetAndValidation(t *testing.T) {
	t.Setenv(testctl.EnvFlag, "1")
	h := buildWithTestControl(t)

	for _, bad := range []string{
		`{"behaviour":"explode","pair":"BTC-USDT"}`,
		`{"behaviour":"partial","fraction":"0","pair":"BTC-USDT"}`,
		`{"behaviour":"partial","fraction":"1","pair":"BTC-USDT"}`,
		`{"behaviour":"partial","pair":"BTC-USDT"}`,
		`{"behaviour":"reject","pair":"NOT-APAIR"}`,
		`{"behaviour":"reject"}`,
	} {
		if st, r := h.req(t, "POST", "/_test/next-order", bad, nil); st != 400 {
			t.Fatalf("arm %s = %d, want 400 (%v)", bad, st, r)
		}
	}

	// IRT and RLS spellings key the same market, so a spec cannot arm one and
	// have the order miss it on the other.
	if st, _ := h.req(t, "POST", "/_test/next-order", `{"behaviour":"reject","pair":"BTC-RLS"}`, nil); st != 200 {
		t.Fatalf("arm BTC-RLS: %d", st)
	}
	_, r := h.req(t, "GET", "/_test/state", "", nil)
	if r["armed"].(map[string]any)["BTC-IRT"] == nil {
		t.Fatalf("BTC-RLS did not canonicalise to BTC-IRT: %v", r["armed"])
	}

	if st, r := h.req(t, "POST", "/_test/reset", "", nil); st != 200 || len(r["armed"].(map[string]any)) != 0 {
		t.Fatalf("reset: %d %v", st, r)
	}
}

// rawWithBody is `raw` with a request body, for the POST 404 checks.
func (h *harness) rawWithBody(t *testing.T, method, target, body string) (int, string) {
	t.Helper()
	var rq *http.Request
	if body != "" {
		rq, _ = http.NewRequest(method, target, strings.NewReader(body))
	} else {
		rq, _ = http.NewRequest(method, target, nil)
	}
	rq.Header.Set("Content-Type", "application/json")
	resp, err := h.app.Test(rq, fiber.TestConfig{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}
