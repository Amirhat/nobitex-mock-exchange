package tidb_test

// Integration tests for the TiDB-backed store. They run against a real TiDB via
// either:
//   - a testcontainer (set NOBITEX_TIDB_TESTCONTAINER=1; needs a Docker daemon), or
//   - a running TiDB (set NOBITEX_TIDB_HOST / NOBITEX_TIDB_PORT, default 127.0.0.1:4000).
//
// When neither is reachable the tests skip, so `go test ./...` stays green on a
// laptop without infra while CI (with Docker) exercises the real SQL paths:
// the FOR UPDATE wallet transaction, rollback on invariant violation, the
// strict corrupt-balance abort, and the stop-order `triggered` column round trip.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"nobitex-exchange/internal/config"
	"nobitex-exchange/internal/domain/entities"
	"nobitex-exchange/internal/domain/money"
	"nobitex-exchange/internal/repos"
	"nobitex-exchange/internal/repos/tidb"
	appstore "nobitex-exchange/internal/store"

	tidbmod "github.com/testcontainers/testcontainers-go/modules/tidb"
)

var itCtx = context.Background()

// dial returns a fresh, migrated TiDB store or skips the test.
func dial(t *testing.T) (repos.Store, *sql.DB) {
	t.Helper()
	cfg := config.DatabaseConfig{
		Host: envOr("NOBITEX_TIDB_HOST", "127.0.0.1"), Port: 4000, User: "root",
		Name: "nobitex_exchange_it", MaxOpenConns: 10, MaxIdleConns: 5, ConnMaxLifetime: time.Minute,
	}
	if p := os.Getenv("NOBITEX_TIDB_PORT"); p != "" {
		fmt.Sscanf(p, "%d", &cfg.Port)
	}

	if os.Getenv("NOBITEX_TIDB_TESTCONTAINER") == "1" {
		ctr, err := tidbmod.Run(itCtx, "pingcap/tidb:v8.5.5")
		if err != nil {
			t.Skipf("testcontainer unavailable: %v", err)
		}
		t.Cleanup(func() { _ = ctr.Terminate(itCtx) })
		host, _ := ctr.Host(itCtx)
		port, _ := ctr.MappedPort(itCtx, "4000/tcp")
		cfg.Host = host
		fmt.Sscanf(port.Port(), "%d", &cfg.Port)
	}

	// Fresh schema each run: drop the IT database so migrations start clean.
	if admin, err := sql.Open("mysql", cfg.DSNNoDatabase()); err == nil {
		ctx, cancel := context.WithTimeout(itCtx, 5*time.Second)
		_, _ = admin.ExecContext(ctx, "DROP DATABASE IF EXISTS `"+cfg.Name+"`")
		cancel()
		_ = admin.Close()
	}

	db, err := tidb.Open(itCtx, cfg)
	if err != nil {
		t.Skipf("TiDB unreachable (set NOBITEX_TIDB_HOST or NOBITEX_TIDB_TESTCONTAINER=1): %v", err)
	}
	if err := appstore.Migrate(db); err != nil {
		_ = db.Close()
		t.Fatalf("migrate: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return tidb.NewStore(db), db
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func TestTiDB_CRUDRoundTrip(t *testing.T) {
	s, _ := dial(t)

	u := &entities.User{UID: "uid-1", Username: "alice", Email: "a@b.c", Level: 44}
	if err := s.Users().Create(itCtx, u); err != nil || u.ID == 0 {
		t.Fatalf("create user: %v id=%d", err, u.ID)
	}
	if got, err := s.Users().GetByID(itCtx, u.ID); err != nil || got.Username != "alice" {
		t.Fatalf("get user: %v %+v", err, got)
	}
	if _, err := s.Users().GetByID(itCtx, 99999); !errors.Is(err, repos.ErrNotFound) {
		t.Errorf("missing user = %v", err)
	}
	if got, err := s.Users().GetByUsername(itCtx, "alice"); err != nil || got.ID != u.ID {
		t.Fatalf("by username: %v", err)
	}

	if err := s.Tokens().Create(itCtx, &entities.Token{Token: "tok", UserID: u.ID}); err != nil {
		t.Fatal(err)
	}
	if id, err := s.Tokens().GetUserID(itCtx, "tok"); err != nil || id != u.ID {
		t.Fatalf("token: %v %d", err, id)
	}

	k := &entities.APIKey{UserID: u.ID, PublicKey: "pub", Label: "l", Permissions: "trade"}
	if err := s.APIKeys().Create(itCtx, k); err != nil {
		t.Fatal(err)
	}
	if got, err := s.APIKeys().GetByPublicKey(itCtx, "pub"); err != nil || got.UserID != u.ID {
		t.Fatalf("apikey: %v", err)
	}
	if list, _ := s.APIKeys().ListByUser(itCtx, u.ID); len(list) != 1 {
		t.Fatalf("apikey list = %d", len(list))
	}
	if err := s.APIKeys().Delete(itCtx, u.ID, k.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.APIKeys().Delete(itCtx, u.ID, k.ID); !errors.Is(err, repos.ErrNotFound) {
		t.Errorf("re-delete = %v", err)
	}

	// order with decimals + trades
	o := &entities.Order{UserID: u.ID, Type: "buy", Execution: entities.ExecutionLimit,
		SrcCurrency: "btc", DstCurrency: "rls", Price: money.MustFromString("103300000000"),
		Amount: money.MustFromString("0.001457"), Status: entities.StatusActive}
	if err := s.Orders().Create(itCtx, o); err != nil {
		t.Fatal(err)
	}
	got, err := s.Orders().Get(itCtx, o.ID)
	if err != nil || money.String(got.Price) != "103300000000" || money.String(got.Amount) != "0.001457" {
		t.Fatalf("order round-trip lost precision: %+v (%v)", got, err)
	}
	tr := &entities.Trade{OrderID: o.ID, UserID: u.ID, SrcCurrency: "btc", DstCurrency: "rls",
		Type: "buy", Price: money.MustFromString("103300000000"), Amount: money.MustFromString("0.001"),
		Total: money.MustFromString("103300000"), Fee: money.MustFromString("0.0000025"), FeeCurrency: "btc"}
	if err := s.Trades().Create(itCtx, tr); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.Trades().List(itCtx, repos.TradeFilter{UserID: u.ID}); len(list) != 1 || money.String(list[0].Fee) != "0.0000025" {
		t.Fatalf("trade list: %+v", list)
	}
}

func TestTiDB_WalletApplyRollbackAndInvariants(t *testing.T) {
	s, db := dial(t)
	w := s.Wallets()

	if _, err := w.Apply(itCtx, repos.WalletMutation{UserID: 1, Currency: "rls", BalanceDelta: money.MustFromString("100"), Type: entities.TxnDeposit}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Apply(itCtx, repos.WalletMutation{UserID: 1, Currency: "rls", BlockedDelta: money.MustFromString("40"), Type: entities.TxnReserve}); err != nil {
		t.Fatal(err)
	}

	// invariant violation -> ErrInsufficientBalance AND transaction rolled back
	before, _ := w.Get(itCtx, 1, "rls")
	if _, err := w.Apply(itCtx, repos.WalletMutation{UserID: 1, Currency: "rls", BlockedDelta: money.MustFromString("1000"), Type: "x"}); !errors.Is(err, repos.ErrInsufficientBalance) {
		t.Fatalf("over-reserve = %v", err)
	}
	after, _ := w.Get(itCtx, 1, "rls")
	if !after.Balance.Equal(before.Balance) || !after.Blocked.Equal(before.Blocked) {
		t.Fatalf("failed apply mutated state: before %+v after %+v", before, after)
	}
	// the failed apply recorded no ledger row
	var txnCount int
	if err := db.QueryRow("SELECT COUNT(*) FROM wallet_transactions WHERE user_id=1").Scan(&txnCount); err != nil {
		t.Fatal(err)
	}
	if txnCount != 2 { // deposit + reserve only
		t.Fatalf("ledger rows = %d, want 2 (failed apply must not write)", txnCount)
	}
}

func TestTiDB_CorruptBalanceAborts(t *testing.T) {
	s, db := dial(t)
	w := s.Wallets()
	if _, err := w.Apply(itCtx, repos.WalletMutation{UserID: 2, Currency: "rls", BalanceDelta: money.MustFromString("100"), Type: entities.TxnDeposit}); err != nil {
		t.Fatal(err)
	}
	// corrupt the persisted balance out-of-band
	if _, err := db.Exec("UPDATE wallets SET balance='not-a-number' WHERE user_id=2 AND currency='rls'"); err != nil {
		t.Fatal(err)
	}
	// a subsequent apply must ABORT (not silently zero the balance)
	if _, err := w.Apply(itCtx, repos.WalletMutation{UserID: 2, Currency: "rls", BalanceDelta: money.MustFromString("1"), Type: "x"}); err == nil {
		t.Fatal("apply over corrupt balance should error")
	}
	// balance still the corrupt string (not overwritten with a bogus value)
	var bal string
	db.QueryRow("SELECT balance FROM wallets WHERE user_id=2 AND currency='rls'").Scan(&bal)
	if bal != "not-a-number" {
		t.Fatalf("corrupt balance was overwritten to %q", bal)
	}
}

func TestTiDB_StopTriggeredColumnRoundTrip(t *testing.T) {
	s, _ := dial(t)
	o := &entities.Order{UserID: 3, Type: "buy", Execution: entities.ExecutionStopMarket,
		SrcCurrency: "btc", DstCurrency: "rls", StopPrice: money.MustFromString("100"),
		Amount: money.MustFromString("0.001"), Status: entities.StatusActive}
	if err := s.Orders().Create(itCtx, o); err != nil {
		t.Fatal(err)
	}
	fresh, _ := s.Orders().Get(itCtx, o.ID)
	if fresh.Triggered {
		t.Fatal("new stop order should not be triggered")
	}
	// fire the stop: Triggered flips, Execution must stay StopMarket
	o.Triggered = true
	if err := s.Orders().Update(itCtx, o); err != nil {
		t.Fatal(err)
	}
	reloaded, _ := s.Orders().Get(itCtx, o.ID)
	if !reloaded.Triggered {
		t.Fatal("triggered flag not persisted (the review parity bug)")
	}
	if reloaded.Execution != entities.ExecutionStopMarket {
		t.Fatalf("execution mutated on the wire to %s", reloaded.Execution)
	}
}

func TestTiDB_LifecycleAndWalletReads(t *testing.T) {
	s, _ := dial(t)
	if s.Kind() != "tidb" {
		t.Errorf("Kind = %s", s.Kind())
	}
	if err := s.Ping(itCtx); err != nil {
		t.Errorf("ping: %v", err)
	}

	w := s.Wallets()
	// GetOrCreate: create then return-existing
	a, err := w.GetOrCreate(itCtx, 42, "rls")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := w.GetOrCreate(itCtx, 42, "rls")
	if a.ID != b.ID {
		t.Fatal("GetOrCreate created a duplicate")
	}
	// Get missing
	if _, err := w.Get(itCtx, 42, "btc"); !errors.Is(err, repos.ErrNotFound) {
		t.Errorf("missing wallet = %v", err)
	}
	// mutate + List + ListTransactions (default limit and currency filter)
	w.Apply(itCtx, repos.WalletMutation{UserID: 42, Currency: "rls", BalanceDelta: money.MustFromString("100"), Type: entities.TxnDeposit})
	w.Apply(itCtx, repos.WalletMutation{UserID: 42, Currency: "btc", BalanceDelta: money.MustFromString("1"), Type: entities.TxnDeposit})
	if list, _ := w.List(itCtx, 42); len(list) != 2 {
		t.Errorf("wallet list = %d, want 2", len(list))
	}
	if all, _ := w.ListTransactions(itCtx, 42, "", 0); len(all) != 2 {
		t.Errorf("txns = %d, want 2", len(all))
	}
	if rls, _ := w.ListTransactions(itCtx, 42, "rls", 10); len(rls) != 1 {
		t.Errorf("rls txns = %d, want 1", len(rls))
	}

	// not-found scan paths across repos
	if _, err := s.Users().GetByUsername(itCtx, "ghost"); !errors.Is(err, repos.ErrNotFound) {
		t.Errorf("username scan = %v", err)
	}
	if _, err := s.Tokens().GetUserID(itCtx, "ghost"); !errors.Is(err, repos.ErrNotFound) {
		t.Errorf("token scan = %v", err)
	}
	if _, err := s.APIKeys().GetByPublicKey(itCtx, "ghost"); !errors.Is(err, repos.ErrNotFound) {
		t.Errorf("apikey scan = %v", err)
	}
	if _, err := s.Orders().Get(itCtx, 999999); !errors.Is(err, repos.ErrNotFound) {
		t.Errorf("order scan = %v", err)
	}
}

func TestTiDB_OrderListFilters(t *testing.T) {
	s, _ := dial(t)
	mk := func(status, src, dst string) {
		s.Orders().Create(itCtx, &entities.Order{UserID: 5, Type: "buy", Execution: entities.ExecutionLimit,
			SrcCurrency: src, DstCurrency: dst, Amount: money.MustFromString("1"), Status: status})
	}
	mk(entities.StatusActive, "btc", "rls")
	mk(entities.StatusDone, "btc", "rls")
	mk(entities.StatusActive, "eth", "usdt")

	if got, _ := s.Orders().List(itCtx, repos.OrderFilter{UserID: 5}); len(got) != 3 {
		t.Errorf("all = %d", len(got))
	}
	if got, _ := s.Orders().List(itCtx, repos.OrderFilter{UserID: 5, OnlyOpen: true}); len(got) != 2 {
		t.Errorf("open = %d", len(got))
	}
	if got, _ := s.Orders().List(itCtx, repos.OrderFilter{UserID: 5, Status: entities.StatusDone}); len(got) != 1 {
		t.Errorf("done = %d", len(got))
	}
	if got, _ := s.Orders().List(itCtx, repos.OrderFilter{UserID: 5, SrcCurrency: "eth", DstCurrency: "usdt"}); len(got) != 1 {
		t.Errorf("market filter = %d", len(got))
	}
	if got, _ := s.Orders().List(itCtx, repos.OrderFilter{UserID: 5, Limit: 1}); len(got) != 1 {
		t.Errorf("limit = %d", len(got))
	}
}
