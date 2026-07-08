package trading

import (
	"context"
	"testing"
	"time"

	"nobitex-exchange/internal/config"
	"nobitex-exchange/internal/domain/entities"
	"nobitex-exchange/internal/domain/money"
	"nobitex-exchange/internal/marketdata"
	"nobitex-exchange/internal/repos"
	"nobitex-exchange/internal/repos/memory"

	"github.com/shopspring/decimal"
	"go.uber.org/zap"
)

const userID = int64(1)

func setup(t *testing.T) (*Service, repos.Store, *marketdata.Store) {
	t.Helper()
	store := memory.New()
	md := marketdata.New()
	// Wire prices are Toman; the store converts to rials (x10): best ask
	// 103300000000 rls, best bid 103000000000 rls.
	md.ApplyOrderbook("BTC-IRT",
		[][2]string{{"10330000000", "0.5"}, {"10340000000", "1.0"}},
		[][2]string{{"10300000000", "0.4"}, {"10290000000", "0.6"}},
		time.Now().UnixNano())
	cfg := &config.Config{
		Fees:   config.FeesConfig{Maker: "0.0025", Taker: "0.0025"},
		Market: config.MarketConfig{FallbackFillDelay: 30 * time.Millisecond, MatchInterval: 50 * time.Millisecond},
	}
	return New(store, md, cfg, zap.NewNop()), store, md
}

func credit(t *testing.T, store repos.Store, currency, amount string) {
	t.Helper()
	if _, err := store.Wallets().Apply(context.Background(), repos.WalletMutation{
		UserID: userID, Currency: currency, BalanceDelta: decimal.RequireFromString(amount), Type: "seed",
	}); err != nil {
		t.Fatal(err)
	}
}

func bal(t *testing.T, store repos.Store, currency string) string {
	t.Helper()
	w, err := store.Wallets().Get(context.Background(), userID, currency)
	if err != nil {
		return "0"
	}
	_ = err
	return money.String(w.Balance)
}

func TestLimitBuyFillsWithFee(t *testing.T) {
	svc, store, _ := setup(t)
	credit(t, store, "rls", "100000000000")

	o, perr := svc.PlaceOrder(context.Background(), PlaceRequest{
		UserID: userID, Type: "buy", Execution: "limit",
		SrcCurrency: "btc", DstCurrency: "rls", Amount: "0.001", Price: "103300000000",
	})
	if perr != nil {
		t.Fatalf("place: %v", perr)
	}
	if o.Status != entities.StatusDone {
		t.Fatalf("status = %s, want Done", o.Status)
	}
	// rls: 100000000000 - 0.001*103300000000 = 99896700000
	if got := bal(t, store, "rls"); got != "99896700000" {
		t.Errorf("rls balance = %s, want 99896700000", got)
	}
	// btc: 0.001 - 0.0025% fee = 0.0009975
	if got := bal(t, store, "btc"); got != "0.0009975" {
		t.Errorf("btc balance = %s, want 0.0009975", got)
	}
	if money.String(o.Fee) != "0.0000025" {
		t.Errorf("fee = %s, want 0.0000025", money.String(o.Fee))
	}
}

func TestSellFillsFeeInQuote(t *testing.T) {
	svc, store, _ := setup(t)
	credit(t, store, "btc", "1")

	o, perr := svc.PlaceOrder(context.Background(), PlaceRequest{
		UserID: userID, Type: "sell", Execution: "limit",
		SrcCurrency: "btc", DstCurrency: "rls", Amount: "0.001", Price: "103000000000",
	})
	if perr != nil {
		t.Fatalf("place: %v", perr)
	}
	if o.Status != entities.StatusDone {
		t.Fatalf("status = %s, want Done", o.Status)
	}
	// btc: 1 - 0.001 = 0.999
	if got := bal(t, store, "btc"); got != "0.999" {
		t.Errorf("btc = %s, want 0.999", got)
	}
	// rls: 0.001*103000000000 - 0.25% = 103000000 - 257500 = 102742500
	if got := bal(t, store, "rls"); got != "102742500" {
		t.Errorf("rls = %s, want 102742500", got)
	}
}

func TestInsufficientBalanceRejected(t *testing.T) {
	svc, store, _ := setup(t)
	credit(t, store, "rls", "1000") // far too little
	_, perr := svc.PlaceOrder(context.Background(), PlaceRequest{
		UserID: userID, Type: "buy", Execution: "limit",
		SrcCurrency: "btc", DstCurrency: "rls", Amount: "0.001", Price: "103300000000",
	})
	if perr == nil || perr.Code != "OverValueOrder" {
		t.Fatalf("expected OverValueOrder, got %v", perr)
	}
}

func TestRestingLimitBlocksAndCancelReleases(t *testing.T) {
	svc, store, _ := setup(t)
	credit(t, store, "rls", "100000000000")
	o, perr := svc.PlaceOrder(context.Background(), PlaceRequest{
		UserID: userID, Type: "buy", Execution: "limit",
		SrcCurrency: "btc", DstCurrency: "rls", Amount: "0.001", Price: "90000000000", // below ask, rests
	})
	if perr != nil {
		t.Fatal(perr)
	}
	if o.Status != entities.StatusActive {
		t.Fatalf("status = %s, want Active", o.Status)
	}
	w, _ := store.Wallets().Get(context.Background(), userID, "rls")
	if money.String(w.Blocked) != "90000000" { // 0.001 * 90000000000
		t.Fatalf("blocked = %s, want 90000000", money.String(w.Blocked))
	}
	if _, perr := svc.Cancel(context.Background(), userID, o.ID); perr != nil {
		t.Fatal(perr)
	}
	w, _ = store.Wallets().Get(context.Background(), userID, "rls")
	if !w.Blocked.IsZero() {
		t.Fatalf("blocked after cancel = %s, want 0", money.String(w.Blocked))
	}
}

// newFallbackService builds a service over an EMPTY market (no book) with a
// configured placeholder fallback price of 100 rials.
func newFallbackService(store *memory.Store) *Service {
	md := marketdata.New()
	cfg := &config.Config{
		Fees: config.FeesConfig{Maker: "0.0025", Taker: "0.0025"},
		Market: config.MarketConfig{
			FallbackFillDelay: time.Millisecond,
			MatchInterval:     10 * time.Millisecond,
			FallbackPrice:     "100",
		},
	}
	return New(store, md, cfg, zap.NewNop())
}

func TestMarketFallbackFillWhenNoBook(t *testing.T) {
	store := memory.New()
	svc := newFallbackService(store)
	credit(t, store, "rls", "1000")

	o, perr := svc.PlaceOrder(context.Background(), PlaceRequest{
		UserID: userID, Type: "buy", Execution: "market",
		SrcCurrency: "btc", DstCurrency: "rls", Amount: "0.001",
	})
	if perr != nil {
		t.Fatal(perr)
	}
	// Fallback fills are sweep-driven now (survives restarts, no timer leaks).
	time.Sleep(5 * time.Millisecond)
	svc.sweep()

	got, _ := store.Orders().Get(context.Background(), o.ID)
	if got.Status != entities.StatusDone {
		t.Fatalf("fallback did not fill: status = %s", got.Status)
	}
	// Debit must have happened at the fallback price: 0.001 * 100 = 0.1 rls.
	if b := bal(t, store, "rls"); b != "999.9" {
		t.Errorf("rls balance = %s, want 999.9", b)
	}
	if b := bal(t, store, "btc"); b != "0.0009975" {
		t.Errorf("btc balance = %s, want 0.0009975 (fee deducted)", b)
	}
}

// Regression (review C1): a market fill whose debit cannot be covered must
// never credit the received asset. With no balance at all, the fallback fill
// aborts and the order is canceled — no minted funds.
func TestFallbackInsufficientBalanceCancels(t *testing.T) {
	store := memory.New()
	svc := newFallbackService(store)
	// no rls credited at all

	o, perr := svc.PlaceOrder(context.Background(), PlaceRequest{
		UserID: userID, Type: "buy", Execution: "market",
		SrcCurrency: "btc", DstCurrency: "rls", Amount: "0.001",
	})
	if perr != nil {
		t.Fatal(perr)
	}
	time.Sleep(5 * time.Millisecond)
	svc.sweep()

	got, _ := store.Orders().Get(context.Background(), o.ID)
	if got.Status != entities.StatusCanceled {
		t.Fatalf("uncovered fallback fill should cancel, got %s", got.Status)
	}
	if b := bal(t, store, "btc"); b != "0" {
		t.Fatalf("btc minted from nothing: %s", b)
	}
}

// Regression (review C1): market orders with a live book are balance-prechecked
// and rejected with the real Nobitex OverValueOrder code.
func TestMarketBuyInsufficientBalanceRejected(t *testing.T) {
	svc, store, _ := setup(t)
	credit(t, store, "rls", "1000") // book cost for 0.001 BTC is ~103,300,000

	_, perr := svc.PlaceOrder(context.Background(), PlaceRequest{
		UserID: userID, Type: "buy", Execution: "market",
		SrcCurrency: "btc", DstCurrency: "rls", Amount: "0.001",
	})
	if perr == nil || perr.Code != "OverValueOrder" {
		t.Fatalf("expected OverValueOrder, got %v", perr)
	}
	if b := bal(t, store, "btc"); b != "0" {
		t.Fatalf("btc credited despite rejection: %s", b)
	}
	orders, _ := store.Orders().List(context.Background(), repos.OrderFilter{UserID: userID})
	if len(orders) != 0 {
		t.Fatalf("rejected order was persisted: %d rows", len(orders))
	}
}

func TestMarketSellInsufficientBalanceRejected(t *testing.T) {
	svc, store, _ := setup(t)
	credit(t, store, "btc", "0.0001") // selling 0.001

	_, perr := svc.PlaceOrder(context.Background(), PlaceRequest{
		UserID: userID, Type: "sell", Execution: "market",
		SrcCurrency: "btc", DstCurrency: "rls", Amount: "0.001",
	})
	if perr == nil || perr.Code != "OverValueOrder" {
		t.Fatalf("expected OverValueOrder, got %v", perr)
	}
}

// Regression (review C2): canceling a market order (which never reserved) must
// not release blocked funds belonging to OTHER orders.
func TestCancelMarketOrderNoSpuriousRelease(t *testing.T) {
	store := memory.New()
	svc := newFallbackService(store) // empty book: market orders rest until swept
	credit(t, store, "btc", "1")

	// A resting limit sell blocks the full 1 BTC.
	limit, perr := svc.PlaceOrder(context.Background(), PlaceRequest{
		UserID: userID, Type: "sell", Execution: "limit",
		SrcCurrency: "btc", DstCurrency: "rls", Amount: "1", Price: "103000000000",
	})
	if perr != nil {
		t.Fatal(perr)
	}
	if limit.Status != entities.StatusActive {
		t.Fatalf("limit should rest, got %s", limit.Status)
	}
	// Market sell 0.5: precheck requires 0.5 ACTIVE — everything is blocked by
	// the limit order, so this must be rejected outright.
	_, perr = svc.PlaceOrder(context.Background(), PlaceRequest{
		UserID: userID, Type: "sell", Execution: "market",
		SrcCurrency: "btc", DstCurrency: "rls", Amount: "0.5",
	})
	if perr == nil || perr.Code != "OverValueOrder" {
		t.Fatalf("expected OverValueOrder for fully-blocked balance, got %v", perr)
	}

	// Cancel the limit, top up, place + cancel a market sell: blocked stays 0.
	if _, perr := svc.Cancel(context.Background(), userID, limit.ID); perr != nil {
		t.Fatal(perr)
	}
	mo, perr := svc.PlaceOrder(context.Background(), PlaceRequest{
		UserID: userID, Type: "sell", Execution: "market",
		SrcCurrency: "btc", DstCurrency: "rls", Amount: "0.5",
	})
	if perr != nil {
		t.Fatal(perr)
	}
	if _, perr := svc.Cancel(context.Background(), userID, mo.ID); perr != nil {
		t.Fatal(perr)
	}
	w, _ := store.Wallets().Get(context.Background(), userID, "btc")
	if !w.Blocked.IsZero() {
		t.Fatalf("cancel of unreserved market order changed blocked: %s", money.String(w.Blocked))
	}
}

// Regression (review C3/M1): a fired stop keeps its placed execution on the
// wire (Triggered flag persisted instead), and repeated sweeps never release
// the reservation twice.
func TestStopMarketTriggerImmutableExecutionNoDoubleRelease(t *testing.T) {
	store := memory.New()
	md := marketdata.New()
	cfg := &config.Config{
		Fees:   config.FeesConfig{Maker: "0.0025", Taker: "0.0025"},
		Market: config.MarketConfig{FallbackFillDelay: time.Hour, MatchInterval: 10 * time.Millisecond, FallbackPrice: "0"},
	}
	svc := New(store, md, cfg, zap.NewNop())
	credit(t, store, "rls", "1000000")

	o, perr := svc.PlaceOrder(context.Background(), PlaceRequest{
		UserID: userID, Type: "buy", Execution: "stop_market",
		SrcCurrency: "btc", DstCurrency: "rls", Amount: "0.001", StopPrice: "100",
	})
	if perr != nil {
		t.Fatal(perr)
	}
	w, _ := store.Wallets().Get(context.Background(), userID, "rls")
	if money.String(w.Blocked) != "0.1" { // 0.001 * 100
		t.Fatalf("reserve = %s, want 0.1", money.String(w.Blocked))
	}

	// Trigger: a trade at/above the stop price, but an EMPTY book (no asks), so
	// the triggered order cannot fill and stays Active.
	md.ApplyTrade("BTC-IRT", "buy", "15", "1", time.Now().UnixNano()) // 150 rls stored (Toman wire x10)
	svc.sweep()

	got, _ := store.Orders().Get(context.Background(), o.ID)
	if got.Execution != entities.ExecutionStopMarket {
		t.Fatalf("execution mutated to %s; must stay StopMarket on the wire", got.Execution)
	}
	if !got.Triggered {
		t.Fatal("trigger not persisted")
	}
	if got.Status != entities.StatusActive {
		t.Fatalf("status = %s, want Active (no liquidity, fallback disabled)", got.Status)
	}
	w, _ = store.Wallets().Get(context.Background(), userID, "rls")
	if !w.Blocked.IsZero() {
		t.Fatalf("stop reservation not released at trigger: %s", money.String(w.Blocked))
	}

	// Sweep repeatedly: the persisted Triggered flag means no re-trigger and no
	// further releases (blocked must remain exactly zero, not go negative or
	// drain other reservations).
	svc.sweep()
	svc.sweep()
	w, _ = store.Wallets().Get(context.Background(), userID, "rls")
	if !w.Blocked.IsZero() {
		t.Fatalf("blocked drifted after repeated sweeps: %s", money.String(w.Blocked))
	}
}

// Resting limit orders are filled by the sweeper once the book crosses.
func TestSweeperFillsRestingLimit(t *testing.T) {
	svc, store, md := setup(t)
	credit(t, store, "rls", "100000000000")

	o, perr := svc.PlaceOrder(context.Background(), PlaceRequest{
		UserID: userID, Type: "buy", Execution: "limit",
		SrcCurrency: "btc", DstCurrency: "rls", Amount: "0.001", Price: "90000000000",
	})
	if perr != nil {
		t.Fatal(perr)
	}
	if o.Status != entities.StatusActive {
		t.Fatalf("should rest, got %s", o.Status)
	}
	// Book moves down: best ask now crosses the limit (Toman wire x10: ask
	// 89000000000 rls, bid 88000000000 rls).
	md.ApplyOrderbook("BTC-IRT",
		[][2]string{{"8900000000", "1"}},
		[][2]string{{"8800000000", "1"}},
		time.Now().UnixNano())
	svc.sweep()

	got, _ := store.Orders().Get(context.Background(), o.ID)
	if got.Status != entities.StatusDone {
		t.Fatalf("sweeper did not fill crossed limit: %s", got.Status)
	}
	// Fills at the LIMIT price (reservation-exact): 0.001*90000000000 spent.
	if b := bal(t, store, "rls"); b != "99910000000" {
		t.Errorf("rls = %s, want 99910000000", b)
	}
}

func BenchmarkPlaceLimitBuy(b *testing.B) {
	store := memory.New()
	md := marketdata.New()
	md.ApplyOrderbook("BTC-IRT", [][2]string{{"10330000000", "1000000"}}, [][2]string{{"10300000000", "1000000"}}, time.Now().UnixNano())
	cfg := &config.Config{Fees: config.FeesConfig{Maker: "0.0025", Taker: "0.0025"}, Market: config.MarketConfig{}}
	svc := New(store, md, cfg, zap.NewNop())
	_, _ = store.Wallets().Apply(context.Background(), repos.WalletMutation{UserID: userID, Currency: "rls", BalanceDelta: decimal.RequireFromString("1000000000000000000"), Type: "seed"})
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = svc.PlaceOrder(context.Background(), PlaceRequest{
			UserID: userID, Type: "buy", Execution: "limit",
			SrcCurrency: "btc", DstCurrency: "rls", Amount: "0.0001", Price: "103300000000",
		})
	}
}
