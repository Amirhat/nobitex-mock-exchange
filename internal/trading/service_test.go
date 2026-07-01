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
	md.ApplyOrderbook("BTC-IRT",
		[][2]string{{"103300000000", "0.5"}, {"103400000000", "1.0"}},
		[][2]string{{"103000000000", "0.4"}, {"102900000000", "0.6"}},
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

func TestMarketFallbackFillWhenNoBook(t *testing.T) {
	store := memory.New()
	md := marketdata.New() // empty: no book
	cfg := &config.Config{
		Fees:   config.FeesConfig{Maker: "0.0025", Taker: "0.0025"},
		Market: config.MarketConfig{FallbackFillDelay: 20 * time.Millisecond, MatchInterval: 50 * time.Millisecond},
	}
	svc := New(store, md, cfg, zap.NewNop())
	o, perr := svc.PlaceOrder(context.Background(), PlaceRequest{
		UserID: userID, Type: "buy", Execution: "market",
		SrcCurrency: "btc", DstCurrency: "rls", Amount: "0.001",
	})
	if perr != nil {
		t.Fatal(perr)
	}
	// initially active (awaiting fallback timer)
	time.Sleep(80 * time.Millisecond)
	got, _ := store.Orders().Get(context.Background(), o.ID)
	if got.Status != entities.StatusDone {
		t.Fatalf("fallback did not fill: status = %s", got.Status)
	}
}

func BenchmarkPlaceLimitBuy(b *testing.B) {
	store := memory.New()
	md := marketdata.New()
	md.ApplyOrderbook("BTC-IRT", [][2]string{{"103300000000", "1000000"}}, [][2]string{{"103000000000", "1000000"}}, time.Now().UnixNano())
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
