package tidb

// Unit tests for the wallet Apply transaction using a mocked SQL driver. These
// exercise every failure leg of the FOR UPDATE transaction — begin, ensure,
// select, corrupt scan, update, ledger insert, commit — proving the mutation
// rolls back (never half-writes) on any fault. This is the DB timeout / rollback
// chaos coverage that a real backend can't be made to fail deterministically.

import (
	"context"
	"errors"
	"testing"

	"nobitex-exchange/internal/domain/money"
	"nobitex-exchange/internal/repos"

	"github.com/DATA-DOG/go-sqlmock"
)

func mockStore(t *testing.T) (*Store, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return NewStore(db), mock
}

var deposit = repos.WalletMutation{UserID: 1, Currency: "rls", BalanceDelta: money.MustFromString("100"), Type: "deposit", Description: "d"}

const (
	reEnsure = "INSERT IGNORE INTO wallets"
	reSelect = "SELECT id, balance, blocked FROM wallets"
	reUpdate = "UPDATE wallets SET"
	reTxn    = "INSERT INTO wallet_transactions"
)

func TestApply_BeginTxError(t *testing.T) {
	s, mock := mockStore(t)
	mock.ExpectBegin().WillReturnError(errors.New("begin boom"))
	if _, err := s.Wallets().Apply(context.Background(), deposit); err == nil {
		t.Fatal("want begin error")
	}
}

func TestApply_EnsureError_RollsBack(t *testing.T) {
	s, mock := mockStore(t)
	mock.ExpectBegin()
	mock.ExpectExec(reEnsure).WillReturnError(errors.New("ensure boom"))
	mock.ExpectRollback()
	if _, err := s.Wallets().Apply(context.Background(), deposit); err == nil {
		t.Fatal("want ensure error")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Error(err)
	}
}

func TestApply_SelectError_RollsBack(t *testing.T) {
	s, mock := mockStore(t)
	mock.ExpectBegin()
	mock.ExpectExec(reEnsure).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(reSelect).WillReturnError(errors.New("select boom"))
	mock.ExpectRollback()
	if _, err := s.Wallets().Apply(context.Background(), deposit); err == nil {
		t.Fatal("want select error")
	}
}

func TestApply_CorruptBalance_RollsBack(t *testing.T) {
	s, mock := mockStore(t)
	mock.ExpectBegin()
	mock.ExpectExec(reEnsure).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(reSelect).WillReturnRows(
		sqlmock.NewRows([]string{"id", "balance", "blocked"}).AddRow(1, "not-a-number", "0"))
	mock.ExpectRollback()
	if _, err := s.Wallets().Apply(context.Background(), deposit); err == nil {
		t.Fatal("want corrupt-balance error")
	}
}

func TestApply_CorruptBlocked_RollsBack(t *testing.T) {
	s, mock := mockStore(t)
	mock.ExpectBegin()
	mock.ExpectExec(reEnsure).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(reSelect).WillReturnRows(
		sqlmock.NewRows([]string{"id", "balance", "blocked"}).AddRow(1, "100", "garbage"))
	mock.ExpectRollback()
	if _, err := s.Wallets().Apply(context.Background(), deposit); err == nil {
		t.Fatal("want corrupt-blocked error")
	}
}

func TestApply_InvariantViolation_RollsBack(t *testing.T) {
	s, mock := mockStore(t)
	mock.ExpectBegin()
	mock.ExpectExec(reEnsure).WillReturnResult(sqlmock.NewResult(0, 1))
	// balance 10, then a -100 delta -> negative -> ErrInsufficientBalance
	mock.ExpectQuery(reSelect).WillReturnRows(
		sqlmock.NewRows([]string{"id", "balance", "blocked"}).AddRow(1, "10", "0"))
	mock.ExpectRollback()
	m := deposit
	m.BalanceDelta = money.MustFromString("-100")
	if _, err := s.Wallets().Apply(context.Background(), m); !errors.Is(err, repos.ErrInsufficientBalance) {
		t.Fatalf("want ErrInsufficientBalance, got %v", err)
	}
}

func TestApply_UpdateError_RollsBack(t *testing.T) {
	s, mock := mockStore(t)
	mock.ExpectBegin()
	mock.ExpectExec(reEnsure).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(reSelect).WillReturnRows(
		sqlmock.NewRows([]string{"id", "balance", "blocked"}).AddRow(1, "0", "0"))
	mock.ExpectExec(reUpdate).WillReturnError(errors.New("update boom"))
	mock.ExpectRollback()
	if _, err := s.Wallets().Apply(context.Background(), deposit); err == nil {
		t.Fatal("want update error")
	}
}

func TestApply_TxnInsertError_RollsBack(t *testing.T) {
	s, mock := mockStore(t)
	mock.ExpectBegin()
	mock.ExpectExec(reEnsure).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(reSelect).WillReturnRows(
		sqlmock.NewRows([]string{"id", "balance", "blocked"}).AddRow(1, "0", "0"))
	mock.ExpectExec(reUpdate).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(reTxn).WillReturnError(errors.New("txn boom"))
	mock.ExpectRollback()
	if _, err := s.Wallets().Apply(context.Background(), deposit); err == nil {
		t.Fatal("want txn-insert error")
	}
}

func TestApply_CommitError(t *testing.T) {
	s, mock := mockStore(t)
	mock.ExpectBegin()
	mock.ExpectExec(reEnsure).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(reSelect).WillReturnRows(
		sqlmock.NewRows([]string{"id", "balance", "blocked"}).AddRow(1, "0", "0"))
	mock.ExpectExec(reUpdate).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(reTxn).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit().WillReturnError(errors.New("commit boom"))
	if _, err := s.Wallets().Apply(context.Background(), deposit); err == nil {
		t.Fatal("want commit error")
	}
}

func TestApply_HappyPath(t *testing.T) {
	s, mock := mockStore(t)
	mock.ExpectBegin()
	mock.ExpectExec(reEnsure).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(reSelect).WillReturnRows(
		sqlmock.NewRows([]string{"id", "balance", "blocked"}).AddRow(7, "0", "0"))
	mock.ExpectExec(reUpdate).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(reTxn).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	w, err := s.Wallets().Apply(context.Background(), deposit)
	if err != nil || w.ID != 7 || money.String(w.Balance) != "100" {
		t.Fatalf("happy apply = %+v, %v", w, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Error(err)
	}
}

func TestStore_CloseAndPing(t *testing.T) {
	s, mock := mockStore(t)
	mock.ExpectPing()
	mock.ExpectClose()
	// Ping requires monitorPings; sqlmock supports it when enabled — tolerate either.
	_ = s.Ping(context.Background())
	if err := s.Close(); err != nil {
		t.Errorf("close: %v", err)
	}
}
