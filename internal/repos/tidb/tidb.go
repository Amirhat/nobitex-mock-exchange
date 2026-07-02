package tidb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"nobitex-exchange/internal/domain/entities"
	"nobitex-exchange/internal/domain/money"
	"nobitex-exchange/internal/repos"
)

// Store is the TiDB-backed repos.Store.
type Store struct {
	db *sql.DB
}

// NewStore wraps an open *sql.DB.
func NewStore(db *sql.DB) *Store { return &Store{db: db} }

func (s *Store) Kind() string                   { return "tidb" }
func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }
func (s *Store) Close() error                   { return s.db.Close() }
func (s *Store) Users() repos.UserRepo          { return &userRepo{s.db} }
func (s *Store) Tokens() repos.TokenRepo        { return &tokenRepo{s.db} }
func (s *Store) APIKeys() repos.APIKeyRepo      { return &apiKeyRepo{s.db} }
func (s *Store) Wallets() repos.WalletRepo      { return &walletRepo{s.db} }
func (s *Store) Orders() repos.OrderRepo        { return &orderRepo{s.db} }
func (s *Store) Trades() repos.TradeRepo        { return &tradeRepo{s.db} }

func nowUTC() time.Time { return time.Now().UTC() }

// ---- users ----

type userRepo struct{ db *sql.DB }

func (r *userRepo) Create(ctx context.Context, u *entities.User) error {
	if u.CreatedAt.IsZero() {
		u.CreatedAt = nowUTC()
	}
	res, err := r.db.ExecContext(ctx,
		"INSERT INTO users (uid, username, email, level, created_at) VALUES (?,?,?,?,?)",
		u.UID, u.Username, u.Email, u.Level, u.CreatedAt)
	if err != nil {
		return err
	}
	u.ID, _ = res.LastInsertId()
	return nil
}

func (r *userRepo) GetByID(ctx context.Context, id int64) (*entities.User, error) {
	return scanUser(r.db.QueryRowContext(ctx,
		"SELECT id, uid, username, email, level, created_at FROM users WHERE id=?", id))
}

func (r *userRepo) GetByUsername(ctx context.Context, username string) (*entities.User, error) {
	return scanUser(r.db.QueryRowContext(ctx,
		"SELECT id, uid, username, email, level, created_at FROM users WHERE username=?", username))
}

func scanUser(row *sql.Row) (*entities.User, error) {
	var u entities.User
	err := row.Scan(&u.ID, &u.UID, &u.Username, &u.Email, &u.Level, &u.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, repos.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

// ---- tokens ----

type tokenRepo struct{ db *sql.DB }

func (r *tokenRepo) Create(ctx context.Context, t *entities.Token) error {
	if t.CreatedAt.IsZero() {
		t.CreatedAt = nowUTC()
	}
	_, err := r.db.ExecContext(ctx,
		"INSERT INTO tokens (token, user_id, created_at) VALUES (?,?,?)",
		t.Token, t.UserID, t.CreatedAt)
	return err
}

func (r *tokenRepo) GetUserID(ctx context.Context, token string) (int64, error) {
	var id int64
	err := r.db.QueryRowContext(ctx, "SELECT user_id FROM tokens WHERE token=?", token).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, repos.ErrNotFound
	}
	return id, err
}

// ---- api keys ----

type apiKeyRepo struct{ db *sql.DB }

func (r *apiKeyRepo) Create(ctx context.Context, k *entities.APIKey) error {
	if k.CreatedAt.IsZero() {
		k.CreatedAt = nowUTC()
	}
	res, err := r.db.ExecContext(ctx,
		"INSERT INTO api_keys (user_id, public_key, label, permissions, created_at) VALUES (?,?,?,?,?)",
		k.UserID, k.PublicKey, k.Label, k.Permissions, k.CreatedAt)
	if err != nil {
		return err
	}
	k.ID, _ = res.LastInsertId()
	return nil
}

func (r *apiKeyRepo) GetByPublicKey(ctx context.Context, publicKey string) (*entities.APIKey, error) {
	return scanAPIKey(r.db.QueryRowContext(ctx,
		"SELECT id, user_id, public_key, label, permissions, created_at FROM api_keys WHERE public_key=?", publicKey))
}

func (r *apiKeyRepo) ListByUser(ctx context.Context, userID int64) ([]*entities.APIKey, error) {
	rows, err := r.db.QueryContext(ctx,
		"SELECT id, user_id, public_key, label, permissions, created_at FROM api_keys WHERE user_id=? ORDER BY id", userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*entities.APIKey
	for rows.Next() {
		var k entities.APIKey
		if err := rows.Scan(&k.ID, &k.UserID, &k.PublicKey, &k.Label, &k.Permissions, &k.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, &k)
	}
	return out, rows.Err()
}

func (r *apiKeyRepo) Delete(ctx context.Context, userID, id int64) error {
	res, err := r.db.ExecContext(ctx, "DELETE FROM api_keys WHERE id=? AND user_id=?", id, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return repos.ErrNotFound
	}
	return nil
}

func scanAPIKey(row *sql.Row) (*entities.APIKey, error) {
	var k entities.APIKey
	err := row.Scan(&k.ID, &k.UserID, &k.PublicKey, &k.Label, &k.Permissions, &k.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, repos.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &k, nil
}

// ---- wallets ----

type walletRepo struct{ db *sql.DB }

func (r *walletRepo) ensure(ctx context.Context, q execer, userID int64, currency string) error {
	n := nowUTC()
	_, err := q.ExecContext(ctx,
		"INSERT IGNORE INTO wallets (user_id, currency, balance, blocked, created_at, updated_at) VALUES (?,?,?,?,?,?)",
		userID, currency, "0", "0", n, n)
	return err
}

func (r *walletRepo) GetOrCreate(ctx context.Context, userID int64, currency string) (*entities.Wallet, error) {
	if err := r.ensure(ctx, r.db, userID, currency); err != nil {
		return nil, err
	}
	return r.Get(ctx, userID, currency)
}

func (r *walletRepo) Get(ctx context.Context, userID int64, currency string) (*entities.Wallet, error) {
	return scanWallet(r.db.QueryRowContext(ctx,
		"SELECT id, user_id, currency, balance, blocked, created_at, updated_at FROM wallets WHERE user_id=? AND currency=?",
		userID, currency))
}

func (r *walletRepo) List(ctx context.Context, userID int64) ([]*entities.Wallet, error) {
	rows, err := r.db.QueryContext(ctx,
		"SELECT id, user_id, currency, balance, blocked, created_at, updated_at FROM wallets WHERE user_id=? ORDER BY id", userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*entities.Wallet
	for rows.Next() {
		w, err := scanWalletRows(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (r *walletRepo) Apply(ctx context.Context, m repos.WalletMutation) (*entities.Wallet, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	if err := r.ensure(ctx, tx, m.UserID, m.Currency); err != nil {
		return nil, err
	}
	var id int64
	var balStr, blkStr string
	err = tx.QueryRowContext(ctx,
		"SELECT id, balance, blocked FROM wallets WHERE user_id=? AND currency=? FOR UPDATE",
		m.UserID, m.Currency).Scan(&id, &balStr, &blkStr)
	if err != nil {
		return nil, err
	}
	// Strict parse: a corrupt persisted balance must abort the mutation, not
	// silently become zero and get overwritten.
	bal, err := money.FromString(balStr)
	if err != nil {
		return nil, fmt.Errorf("corrupt balance for wallet %d: %w", id, err)
	}
	blk, err := money.FromString(blkStr)
	if err != nil {
		return nil, fmt.Errorf("corrupt blocked for wallet %d: %w", id, err)
	}
	newBal := bal.Add(m.BalanceDelta)
	newBlk := blk.Add(m.BlockedDelta)
	if newBal.IsNegative() || newBlk.IsNegative() || newBlk.GreaterThan(newBal) {
		return nil, repos.ErrInsufficientBalance
	}
	n := nowUTC()
	if _, err := tx.ExecContext(ctx,
		"UPDATE wallets SET balance=?, blocked=?, updated_at=? WHERE id=?",
		money.String(newBal), money.String(newBlk), n, id); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO wallet_transactions (wallet_id, user_id, currency, amount, balance, type, description, created_at) VALUES (?,?,?,?,?,?,?,?)",
		id, m.UserID, m.Currency, money.String(m.BalanceDelta), money.String(newBal), m.Type, m.Description, n); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &entities.Wallet{
		ID: id, UserID: m.UserID, Currency: m.Currency,
		Balance: newBal, Blocked: newBlk, UpdatedAt: n,
	}, nil
}

func (r *walletRepo) ListTransactions(ctx context.Context, userID int64, currency string, limit int) ([]*entities.WalletTransaction, error) {
	if limit <= 0 {
		limit = 100
	}
	q := "SELECT id, wallet_id, user_id, currency, amount, balance, type, description, created_at FROM wallet_transactions WHERE user_id=?"
	args := []any{userID}
	if currency != "" {
		q += " AND currency=?"
		args = append(args, currency)
	}
	q += " ORDER BY id DESC LIMIT ?"
	args = append(args, limit)

	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*entities.WalletTransaction
	for rows.Next() {
		var t entities.WalletTransaction
		var amt, bal string
		if err := rows.Scan(&t.ID, &t.WalletID, &t.UserID, &t.Currency, &amt, &bal, &t.Type, &t.Description, &t.CreatedAt); err != nil {
			return nil, err
		}
		t.Amount = money.MustFromString(amt)
		t.Balance = money.MustFromString(bal)
		out = append(out, &t)
	}
	return out, rows.Err()
}

func scanWallet(row *sql.Row) (*entities.Wallet, error) {
	var w entities.Wallet
	var bal, blk string
	err := row.Scan(&w.ID, &w.UserID, &w.Currency, &bal, &blk, &w.CreatedAt, &w.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, repos.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	w.Balance = money.MustFromString(bal)
	w.Blocked = money.MustFromString(blk)
	return &w, nil
}

func scanWalletRows(rows *sql.Rows) (*entities.Wallet, error) {
	var w entities.Wallet
	var bal, blk string
	if err := rows.Scan(&w.ID, &w.UserID, &w.Currency, &bal, &blk, &w.CreatedAt, &w.UpdatedAt); err != nil {
		return nil, err
	}
	w.Balance = money.MustFromString(bal)
	w.Blocked = money.MustFromString(blk)
	return &w, nil
}

// ---- orders ----

type orderRepo struct{ db *sql.DB }

const orderCols = "id, user_id, client_order_id, type, execution, src_currency, dst_currency, price, stop_price, amount, matched_amount, average_price, fee, total_price, total_order_price, status, partial, triggered, created_at, updated_at"

func (r *orderRepo) Create(ctx context.Context, o *entities.Order) error {
	if o.CreatedAt.IsZero() {
		o.CreatedAt = nowUTC()
	}
	o.UpdatedAt = o.CreatedAt
	res, err := r.db.ExecContext(ctx,
		"INSERT INTO orders (user_id, client_order_id, type, execution, src_currency, dst_currency, price, stop_price, amount, matched_amount, average_price, fee, total_price, total_order_price, status, partial, triggered, created_at, updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
		o.UserID, o.ClientOrderID, o.Type, o.Execution, o.SrcCurrency, o.DstCurrency,
		money.String(o.Price), money.String(o.StopPrice), money.String(o.Amount),
		money.String(o.MatchedAmount), money.String(o.AveragePrice), money.String(o.Fee),
		money.String(o.TotalPrice), money.String(o.TotalOrderPrice), o.Status, o.Partial,
		o.Triggered, o.CreatedAt, o.UpdatedAt)
	if err != nil {
		return err
	}
	o.ID, _ = res.LastInsertId()
	return nil
}

func (r *orderRepo) Get(ctx context.Context, id int64) (*entities.Order, error) {
	return scanOrder(r.db.QueryRowContext(ctx, "SELECT "+orderCols+" FROM orders WHERE id=?", id))
}

func (r *orderRepo) Update(ctx context.Context, o *entities.Order) error {
	o.UpdatedAt = nowUTC()
	_, err := r.db.ExecContext(ctx,
		"UPDATE orders SET price=?, stop_price=?, matched_amount=?, average_price=?, fee=?, total_price=?, total_order_price=?, status=?, partial=?, triggered=?, updated_at=? WHERE id=?",
		money.String(o.Price), money.String(o.StopPrice), money.String(o.MatchedAmount),
		money.String(o.AveragePrice), money.String(o.Fee), money.String(o.TotalPrice),
		money.String(o.TotalOrderPrice), o.Status, o.Partial, o.Triggered, o.UpdatedAt, o.ID)
	return err
}

func (r *orderRepo) List(ctx context.Context, f repos.OrderFilter) ([]*entities.Order, error) {
	var conds []string
	var args []any
	if f.UserID != 0 {
		conds = append(conds, "user_id=?")
		args = append(args, f.UserID)
	}
	if f.OnlyOpen {
		conds = append(conds, "status=?")
		args = append(args, entities.StatusActive)
	} else if f.Status != "" {
		conds = append(conds, "status=?")
		args = append(args, f.Status)
	}
	if f.SrcCurrency != "" {
		conds = append(conds, "src_currency=?")
		args = append(args, f.SrcCurrency)
	}
	if f.DstCurrency != "" {
		conds = append(conds, "dst_currency=?")
		args = append(args, f.DstCurrency)
	}
	q := "SELECT " + orderCols + " FROM orders"
	if len(conds) > 0 {
		q += " WHERE " + strings.Join(conds, " AND ")
	}
	q += " ORDER BY id DESC"
	if f.Limit > 0 {
		q += " LIMIT ?"
		args = append(args, f.Limit)
	}
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*entities.Order
	for rows.Next() {
		o, err := scanOrderRows(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

type scanner interface {
	Scan(dest ...any) error
}

func scanOrderInto(sc scanner) (*entities.Order, error) {
	var o entities.Order
	var price, stop, amount, matched, avg, fee, total, totalOrder string
	var partial, triggered int
	err := sc.Scan(&o.ID, &o.UserID, &o.ClientOrderID, &o.Type, &o.Execution, &o.SrcCurrency,
		&o.DstCurrency, &price, &stop, &amount, &matched, &avg, &fee, &total, &totalOrder,
		&o.Status, &partial, &triggered, &o.CreatedAt, &o.UpdatedAt)
	if err != nil {
		return nil, err
	}
	o.Price = money.MustFromString(price)
	o.StopPrice = money.MustFromString(stop)
	o.Amount = money.MustFromString(amount)
	o.MatchedAmount = money.MustFromString(matched)
	o.AveragePrice = money.MustFromString(avg)
	o.Fee = money.MustFromString(fee)
	o.TotalPrice = money.MustFromString(total)
	o.TotalOrderPrice = money.MustFromString(totalOrder)
	o.Partial = partial != 0
	o.Triggered = triggered != 0
	return &o, nil
}

func scanOrder(row *sql.Row) (*entities.Order, error) {
	o, err := scanOrderInto(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, repos.ErrNotFound
	}
	return o, err
}

func scanOrderRows(rows *sql.Rows) (*entities.Order, error) { return scanOrderInto(rows) }

// ---- trades ----

type tradeRepo struct{ db *sql.DB }

const tradeCols = "id, order_id, user_id, src_currency, dst_currency, type, price, amount, total, fee, fee_currency, is_maker, created_at"

func (r *tradeRepo) Create(ctx context.Context, t *entities.Trade) error {
	if t.CreatedAt.IsZero() {
		t.CreatedAt = nowUTC()
	}
	res, err := r.db.ExecContext(ctx,
		"INSERT INTO trades (order_id, user_id, src_currency, dst_currency, type, price, amount, total, fee, fee_currency, is_maker, created_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)",
		t.OrderID, t.UserID, t.SrcCurrency, t.DstCurrency, t.Type,
		money.String(t.Price), money.String(t.Amount), money.String(t.Total),
		money.String(t.Fee), t.FeeCurrency, t.IsMaker, t.CreatedAt)
	if err != nil {
		return err
	}
	t.ID, _ = res.LastInsertId()
	return nil
}

func (r *tradeRepo) List(ctx context.Context, f repos.TradeFilter) ([]*entities.Trade, error) {
	var conds []string
	var args []any
	if f.UserID != 0 {
		conds = append(conds, "user_id=?")
		args = append(args, f.UserID)
	}
	if f.OrderID != 0 {
		conds = append(conds, "order_id=?")
		args = append(args, f.OrderID)
	}
	if f.SrcCurrency != "" {
		conds = append(conds, "src_currency=?")
		args = append(args, f.SrcCurrency)
	}
	if f.DstCurrency != "" {
		conds = append(conds, "dst_currency=?")
		args = append(args, f.DstCurrency)
	}
	q := "SELECT " + tradeCols + " FROM trades"
	if len(conds) > 0 {
		q += " WHERE " + strings.Join(conds, " AND ")
	}
	q += " ORDER BY id DESC"
	if f.Limit > 0 {
		q += " LIMIT ?"
		args = append(args, f.Limit)
	}
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*entities.Trade
	for rows.Next() {
		var t entities.Trade
		var price, amount, total, fee string
		var isMaker int
		if err := rows.Scan(&t.ID, &t.OrderID, &t.UserID, &t.SrcCurrency, &t.DstCurrency, &t.Type,
			&price, &amount, &total, &fee, &t.FeeCurrency, &isMaker, &t.CreatedAt); err != nil {
			return nil, err
		}
		t.Price = money.MustFromString(price)
		t.Amount = money.MustFromString(amount)
		t.Total = money.MustFromString(total)
		t.Fee = money.MustFromString(fee)
		t.IsMaker = isMaker != 0
		out = append(out, &t)
	}
	return out, rows.Err()
}

// execer is satisfied by *sql.DB and *sql.Tx.
type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}
