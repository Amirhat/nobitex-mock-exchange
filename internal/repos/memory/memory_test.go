package memory_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"nobitex-exchange/internal/domain/entities"
	"nobitex-exchange/internal/domain/money"
	"nobitex-exchange/internal/repos"
	"nobitex-exchange/internal/repos/memory"
)

var ctx = context.Background()

func newStore() repos.Store { return memory.New() }

func TestStoreLifecycle(t *testing.T) {
	s := newStore()
	if s.Kind() != "memory" {
		t.Errorf("Kind = %s", s.Kind())
	}
	if err := s.Ping(ctx); err != nil {
		t.Error(err)
	}
	if err := s.Close(); err != nil {
		t.Error(err)
	}
}

func TestUsers(t *testing.T) {
	s := newStore()
	// with username -> indexed; preset CreatedAt kept
	ts := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	u := &entities.User{Username: "alice", CreatedAt: ts}
	if err := s.Users().Create(ctx, u); err != nil {
		t.Fatal(err)
	}
	if u.ID == 0 || !u.CreatedAt.Equal(ts) {
		t.Fatalf("create didn't set id / overwrote CreatedAt: %+v", u)
	}
	// without username -> not indexed, CreatedAt auto-set
	u2 := &entities.User{}
	if err := s.Users().Create(ctx, u2); err != nil {
		t.Fatal(err)
	}
	if u2.CreatedAt.IsZero() {
		t.Error("CreatedAt not auto-set")
	}

	if got, err := s.Users().GetByID(ctx, u.ID); err != nil || got.Username != "alice" {
		t.Fatalf("GetByID = %v, %v", got, err)
	}
	if _, err := s.Users().GetByID(ctx, 9999); !errors.Is(err, repos.ErrNotFound) {
		t.Errorf("GetByID missing = %v", err)
	}
	if got, err := s.Users().GetByUsername(ctx, "alice"); err != nil || got.ID != u.ID {
		t.Fatalf("GetByUsername = %v, %v", got, err)
	}
	if _, err := s.Users().GetByUsername(ctx, "nobody"); !errors.Is(err, repos.ErrNotFound) {
		t.Errorf("GetByUsername missing = %v", err)
	}
	// returned copy is independent
	got, _ := s.Users().GetByID(ctx, u.ID)
	got.Username = "mutated"
	again, _ := s.Users().GetByID(ctx, u.ID)
	if again.Username != "alice" {
		t.Error("returned user is not a copy")
	}
}

func TestTokens(t *testing.T) {
	s := newStore()
	if err := s.Tokens().Create(ctx, &entities.Token{Token: "tok", UserID: 7}); err != nil {
		t.Fatal(err)
	}
	if id, err := s.Tokens().GetUserID(ctx, "tok"); err != nil || id != 7 {
		t.Fatalf("GetUserID = %d, %v", id, err)
	}
	if _, err := s.Tokens().GetUserID(ctx, "nope"); !errors.Is(err, repos.ErrNotFound) {
		t.Errorf("missing token = %v", err)
	}
}

func TestAPIKeys(t *testing.T) {
	s := newStore()
	k := &entities.APIKey{UserID: 1, PublicKey: "pub1"}
	k2 := &entities.APIKey{UserID: 1, PublicKey: "pub2"}
	other := &entities.APIKey{UserID: 2, PublicKey: "pub3"}
	for _, x := range []*entities.APIKey{k, k2, other} {
		if err := s.APIKeys().Create(ctx, x); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := s.APIKeys().GetByPublicKey(ctx, "pub1"); err != nil || got.ID != k.ID {
		t.Fatalf("GetByPublicKey = %v, %v", got, err)
	}
	if _, err := s.APIKeys().GetByPublicKey(ctx, "missing"); !errors.Is(err, repos.ErrNotFound) {
		t.Errorf("missing key = %v", err)
	}
	list, _ := s.APIKeys().ListByUser(ctx, 1)
	if len(list) != 2 || list[0].ID > list[1].ID {
		t.Fatalf("ListByUser = %v (want 2 sorted)", list)
	}
	// delete wrong user -> not found; delete missing -> not found; delete ok
	if err := s.APIKeys().Delete(ctx, 999, k.ID); !errors.Is(err, repos.ErrNotFound) {
		t.Errorf("delete wrong user = %v", err)
	}
	if err := s.APIKeys().Delete(ctx, 1, 9999); !errors.Is(err, repos.ErrNotFound) {
		t.Errorf("delete missing = %v", err)
	}
	if err := s.APIKeys().Delete(ctx, 1, k.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.APIKeys().GetByPublicKey(ctx, "pub1"); !errors.Is(err, repos.ErrNotFound) {
		t.Error("key not deleted")
	}
}

func TestWalletsAndApplyInvariants(t *testing.T) {
	s := newStore()
	w := s.Wallets()
	// GetOrCreate creates; second call returns existing
	a, _ := w.GetOrCreate(ctx, 1, "rls")
	b, _ := w.GetOrCreate(ctx, 1, "rls")
	if a.ID != b.ID {
		t.Fatal("GetOrCreate created twice")
	}
	// Get missing
	if _, err := w.Get(ctx, 1, "btc"); !errors.Is(err, repos.ErrNotFound) {
		t.Errorf("Get missing = %v", err)
	}
	// deposit
	if _, err := w.Apply(ctx, repos.WalletMutation{UserID: 1, Currency: "rls", BalanceDelta: money.MustFromString("100"), Type: entities.TxnDeposit}); err != nil {
		t.Fatal(err)
	}
	// reserve within balance
	if _, err := w.Apply(ctx, repos.WalletMutation{UserID: 1, Currency: "rls", BlockedDelta: money.MustFromString("40"), Type: entities.TxnReserve}); err != nil {
		t.Fatal(err)
	}
	got, _ := w.Get(ctx, 1, "rls")
	if money.String(got.Balance) != "100" || money.String(got.Blocked) != "40" || money.String(got.Active()) != "60" {
		t.Fatalf("wallet state wrong: %+v", got)
	}

	// invariant 1: balance would go negative
	if _, err := w.Apply(ctx, repos.WalletMutation{UserID: 1, Currency: "rls", BalanceDelta: money.MustFromString("-1000"), Type: "x"}); !errors.Is(err, repos.ErrInsufficientBalance) {
		t.Errorf("negative-balance = %v", err)
	}
	// invariant 2: blocked would go negative
	if _, err := w.Apply(ctx, repos.WalletMutation{UserID: 1, Currency: "rls", BlockedDelta: money.MustFromString("-1000"), Type: "x"}); !errors.Is(err, repos.ErrInsufficientBalance) {
		t.Errorf("negative-blocked = %v", err)
	}
	// invariant 3: blocked would exceed balance (reserve more than active)
	if _, err := w.Apply(ctx, repos.WalletMutation{UserID: 1, Currency: "rls", BlockedDelta: money.MustFromString("1000"), Type: "x"}); !errors.Is(err, repos.ErrInsufficientBalance) {
		t.Errorf("over-reserve = %v", err)
	}

	// a second-currency deposit (exercises the currency-mismatch skip below)
	if _, err := w.Apply(ctx, repos.WalletMutation{UserID: 1, Currency: "btc", BalanceDelta: money.MustFromString("5"), Type: entities.TxnDeposit}); err != nil {
		t.Fatal(err)
	}

	// List
	list, _ := w.List(ctx, 1)
	if len(list) != 2 {
		t.Fatalf("List = %d wallets, want 2", len(list))
	}
	if l0, _ := w.List(ctx, 999); len(l0) != 0 {
		t.Errorf("List empty user = %d", len(l0))
	}

	// ListTransactions: 3 successful txns recorded (deposit rls, reserve rls,
	// deposit btc); the 3 invariant violations recorded nothing.
	all, _ := w.ListTransactions(ctx, 1, "", 0)
	if len(all) != 3 {
		t.Fatalf("txns = %d, want 3", len(all))
	}
	rls, _ := w.ListTransactions(ctx, 1, "rls", 0)
	if len(rls) != 2 {
		t.Fatalf("rls txns = %d, want 2 (btc skipped by filter)", len(rls))
	}
	one, _ := w.ListTransactions(ctx, 1, "", 1)
	if len(one) != 1 {
		t.Errorf("limit=1 returned %d", len(one))
	}
	if none, _ := w.ListTransactions(ctx, 999, "", 0); len(none) != 0 {
		t.Errorf("empty-user txns = %d", len(none))
	}
}

func TestOrders(t *testing.T) {
	s := newStore()
	or := s.Orders()
	preset := time.Date(2021, 5, 5, 0, 0, 0, 0, time.UTC)
	o := &entities.Order{UserID: 1, Type: "buy", Execution: entities.ExecutionLimit,
		SrcCurrency: "btc", DstCurrency: "rls", Amount: money.MustFromString("1"),
		Status: entities.StatusActive, CreatedAt: preset}
	if err := or.Create(ctx, o); err != nil {
		t.Fatal(err)
	}
	if !o.CreatedAt.Equal(preset) {
		t.Error("preset CreatedAt overwritten")
	}
	// auto CreatedAt
	o2 := &entities.Order{UserID: 1, Type: "sell", Execution: entities.ExecutionMarket,
		SrcCurrency: "eth", DstCurrency: "usdt", Amount: money.MustFromString("2"), Status: entities.StatusDone}
	or.Create(ctx, o2)
	if o2.CreatedAt.IsZero() {
		t.Error("auto CreatedAt not set")
	}

	if got, err := or.Get(ctx, o.ID); err != nil || got.ID != o.ID {
		t.Fatalf("Get = %v, %v", got, err)
	}
	if _, err := or.Get(ctx, 9999); !errors.Is(err, repos.ErrNotFound) {
		t.Errorf("Get missing = %v", err)
	}
	// Update found / missing
	o.Status = entities.StatusCanceled
	if err := or.Update(ctx, o); err != nil {
		t.Fatal(err)
	}
	if err := or.Update(ctx, &entities.Order{ID: 9999}); !errors.Is(err, repos.ErrNotFound) {
		t.Errorf("Update missing = %v", err)
	}

	// List filters — reset with fresh open orders
	s2 := newStore()
	o2r := s2.Orders()
	mk := func(user int64, status, src, dst string) {
		o2r.Create(ctx, &entities.Order{UserID: user, Type: "buy", Execution: entities.ExecutionLimit,
			SrcCurrency: src, DstCurrency: dst, Amount: money.MustFromString("1"), Status: status})
	}
	mk(1, entities.StatusActive, "btc", "rls")
	mk(1, entities.StatusDone, "btc", "rls")
	mk(1, entities.StatusActive, "eth", "usdt")
	mk(2, entities.StatusActive, "btc", "rls")

	if got, _ := o2r.List(ctx, repos.OrderFilter{UserID: 1}); len(got) != 3 {
		t.Errorf("user filter = %d, want 3", len(got))
	}
	if got, _ := o2r.List(ctx, repos.OrderFilter{UserID: 1, OnlyOpen: true}); len(got) != 2 {
		t.Errorf("OnlyOpen = %d, want 2", len(got))
	}
	if got, _ := o2r.List(ctx, repos.OrderFilter{UserID: 1, Status: entities.StatusDone}); len(got) != 1 {
		t.Errorf("Status filter = %d, want 1", len(got))
	}
	if got, _ := o2r.List(ctx, repos.OrderFilter{UserID: 1, SrcCurrency: "eth"}); len(got) != 1 {
		t.Errorf("Src filter = %d, want 1", len(got))
	}
	if got, _ := o2r.List(ctx, repos.OrderFilter{UserID: 1, DstCurrency: "usdt"}); len(got) != 1 {
		t.Errorf("Dst filter = %d, want 1", len(got))
	}
	if got, _ := o2r.List(ctx, repos.OrderFilter{UserID: 1, Limit: 1}); len(got) != 1 {
		t.Errorf("Limit = %d, want 1", len(got))
	}
	// newest-first ordering
	got, _ := o2r.List(ctx, repos.OrderFilter{UserID: 1})
	if got[0].ID < got[len(got)-1].ID {
		t.Error("orders not newest-first")
	}
}

func TestTrades(t *testing.T) {
	s := newStore()
	tr := s.Trades()
	preset := time.Date(2021, 5, 5, 0, 0, 0, 0, time.UTC)
	t0 := &entities.Trade{OrderID: 1, UserID: 1, SrcCurrency: "btc", DstCurrency: "rls", CreatedAt: preset}
	tr.Create(ctx, t0)
	if !t0.CreatedAt.Equal(preset) {
		t.Error("preset trade time overwritten")
	}
	tr.Create(ctx, &entities.Trade{OrderID: 1, UserID: 1, SrcCurrency: "btc", DstCurrency: "rls"})
	tr.Create(ctx, &entities.Trade{OrderID: 2, UserID: 1, SrcCurrency: "eth", DstCurrency: "usdt"})
	tr.Create(ctx, &entities.Trade{OrderID: 3, UserID: 2, SrcCurrency: "btc", DstCurrency: "rls"})

	if got, _ := tr.List(ctx, repos.TradeFilter{UserID: 1}); len(got) != 3 {
		t.Errorf("user filter = %d, want 3", len(got))
	}
	if got, _ := tr.List(ctx, repos.TradeFilter{UserID: 1, OrderID: 1}); len(got) != 2 {
		t.Errorf("order filter = %d, want 2", len(got))
	}
	if got, _ := tr.List(ctx, repos.TradeFilter{UserID: 1, SrcCurrency: "eth"}); len(got) != 1 {
		t.Errorf("src filter = %d, want 1", len(got))
	}
	if got, _ := tr.List(ctx, repos.TradeFilter{UserID: 1, DstCurrency: "usdt"}); len(got) != 1 {
		t.Errorf("dst filter = %d, want 1", len(got))
	}
	if got, _ := tr.List(ctx, repos.TradeFilter{UserID: 1, Limit: 1}); len(got) != 1 {
		t.Errorf("limit = %d, want 1", len(got))
	}
	// newest-first
	got, _ := tr.List(ctx, repos.TradeFilter{UserID: 1})
	if got[0].ID < got[len(got)-1].ID {
		t.Error("trades not newest-first")
	}
}
