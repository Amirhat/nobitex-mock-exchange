// Package memory is an in-memory implementation of repos.Store used as the
// graceful fallback when TiDB is unavailable, and as the backend for unit tests.
// A single mutex serialises all mutations, which (together with the single-writer
// matching engine) gives the atomicity the trading flow relies on.
package memory

import (
	"context"
	"sort"
	"sync"
	"time"

	"nobitex-exchange/internal/domain/entities"
	"nobitex-exchange/internal/repos"

	"github.com/shopspring/decimal"
)

type walletKey struct {
	userID   int64
	currency string
}

// Store is the in-memory repos.Store.
type Store struct {
	mu sync.Mutex

	userSeq  int64
	users    map[int64]*entities.User
	userName map[string]int64

	tokens map[string]int64

	apiKeySeq int64
	apiKeys   map[int64]*entities.APIKey
	apiKeyPub map[string]int64

	walletSeq int64
	wallets   map[walletKey]*entities.Wallet

	txnSeq int64
	txns   []*entities.WalletTransaction

	orderSeq int64
	orders   map[int64]*entities.Order

	tradeSeq int64
	trades   []*entities.Trade
}

// New builds an empty in-memory store.
func New() *Store {
	return &Store{
		users:     map[int64]*entities.User{},
		userName:  map[string]int64{},
		tokens:    map[string]int64{},
		apiKeys:   map[int64]*entities.APIKey{},
		apiKeyPub: map[string]int64{},
		wallets:   map[walletKey]*entities.Wallet{},
		orders:    map[int64]*entities.Order{},
	}
}

func (s *Store) Kind() string               { return "memory" }
func (s *Store) Ping(context.Context) error { return nil }
func (s *Store) Close() error               { return nil }
func (s *Store) Users() repos.UserRepo      { return (*userRepo)(s) }
func (s *Store) Tokens() repos.TokenRepo    { return (*tokenRepo)(s) }
func (s *Store) APIKeys() repos.APIKeyRepo  { return (*apiKeyRepo)(s) }
func (s *Store) Wallets() repos.WalletRepo  { return (*walletRepo)(s) }
func (s *Store) Orders() repos.OrderRepo    { return (*orderRepo)(s) }
func (s *Store) Trades() repos.TradeRepo    { return (*tradeRepo)(s) }

func now() time.Time { return time.Now().UTC() }

// ---- users ----

type userRepo Store

func (r *userRepo) Create(_ context.Context, u *entities.User) error {
	s := (*Store)(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.userSeq++
	u.ID = s.userSeq
	if u.CreatedAt.IsZero() {
		u.CreatedAt = now()
	}
	cp := *u
	s.users[u.ID] = &cp
	if u.Username != "" {
		s.userName[u.Username] = u.ID
	}
	return nil
}

func (r *userRepo) GetByID(_ context.Context, id int64) (*entities.User, error) {
	s := (*Store)(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[id]
	if !ok {
		return nil, repos.ErrNotFound
	}
	cp := *u
	return &cp, nil
}

func (r *userRepo) GetByUsername(_ context.Context, username string) (*entities.User, error) {
	s := (*Store)(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	id, ok := s.userName[username]
	if !ok {
		return nil, repos.ErrNotFound
	}
	u := s.users[id]
	cp := *u
	return &cp, nil
}

// ---- tokens ----

type tokenRepo Store

func (r *tokenRepo) Create(_ context.Context, t *entities.Token) error {
	s := (*Store)(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	if t.CreatedAt.IsZero() {
		t.CreatedAt = now()
	}
	s.tokens[t.Token] = t.UserID
	return nil
}

func (r *tokenRepo) GetUserID(_ context.Context, token string) (int64, error) {
	s := (*Store)(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	id, ok := s.tokens[token]
	if !ok {
		return 0, repos.ErrNotFound
	}
	return id, nil
}

// ---- api keys ----

type apiKeyRepo Store

func (r *apiKeyRepo) Create(_ context.Context, k *entities.APIKey) error {
	s := (*Store)(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.apiKeySeq++
	k.ID = s.apiKeySeq
	if k.CreatedAt.IsZero() {
		k.CreatedAt = now()
	}
	cp := *k
	s.apiKeys[k.ID] = &cp
	s.apiKeyPub[k.PublicKey] = k.ID
	return nil
}

func (r *apiKeyRepo) GetByPublicKey(_ context.Context, publicKey string) (*entities.APIKey, error) {
	s := (*Store)(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	id, ok := s.apiKeyPub[publicKey]
	if !ok {
		return nil, repos.ErrNotFound
	}
	cp := *s.apiKeys[id]
	return &cp, nil
}

func (r *apiKeyRepo) ListByUser(_ context.Context, userID int64) ([]*entities.APIKey, error) {
	s := (*Store)(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*entities.APIKey
	for _, k := range s.apiKeys {
		if k.UserID == userID {
			cp := *k
			out = append(out, &cp)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (r *apiKeyRepo) Delete(_ context.Context, userID, id int64) error {
	s := (*Store)(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	k, ok := s.apiKeys[id]
	if !ok || k.UserID != userID {
		return repos.ErrNotFound
	}
	delete(s.apiKeyPub, k.PublicKey)
	delete(s.apiKeys, id)
	return nil
}

// ---- wallets ----

type walletRepo Store

func (r *walletRepo) getOrCreateLocked(userID int64, currency string) *entities.Wallet {
	s := (*Store)(r)
	key := walletKey{userID, currency}
	w, ok := s.wallets[key]
	if !ok {
		s.walletSeq++
		w = &entities.Wallet{
			ID:        s.walletSeq,
			UserID:    userID,
			Currency:  currency,
			Balance:   decimal.Zero,
			Blocked:   decimal.Zero,
			CreatedAt: now(),
			UpdatedAt: now(),
		}
		s.wallets[key] = w
	}
	return w
}

func (r *walletRepo) GetOrCreate(_ context.Context, userID int64, currency string) (*entities.Wallet, error) {
	s := (*Store)(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := *r.getOrCreateLocked(userID, currency)
	return &cp, nil
}

func (r *walletRepo) Get(_ context.Context, userID int64, currency string) (*entities.Wallet, error) {
	s := (*Store)(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	w, ok := s.wallets[walletKey{userID, currency}]
	if !ok {
		return nil, repos.ErrNotFound
	}
	cp := *w
	return &cp, nil
}

func (r *walletRepo) List(_ context.Context, userID int64) ([]*entities.Wallet, error) {
	s := (*Store)(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*entities.Wallet
	for k, w := range s.wallets {
		if k.userID == userID {
			cp := *w
			out = append(out, &cp)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (r *walletRepo) Apply(_ context.Context, m repos.WalletMutation) (*entities.Wallet, error) {
	s := (*Store)(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	w := r.getOrCreateLocked(m.UserID, m.Currency)
	newBalance := w.Balance.Add(m.BalanceDelta)
	newBlocked := w.Blocked.Add(m.BlockedDelta)
	if newBalance.IsNegative() || newBlocked.IsNegative() || newBlocked.GreaterThan(newBalance) {
		return nil, repos.ErrInsufficientBalance
	}
	w.Balance = newBalance
	w.Blocked = newBlocked
	w.UpdatedAt = now()

	s.txnSeq++
	s.txns = append(s.txns, &entities.WalletTransaction{
		ID:          s.txnSeq,
		WalletID:    w.ID,
		UserID:      m.UserID,
		Currency:    m.Currency,
		Amount:      m.BalanceDelta,
		Balance:     newBalance,
		Type:        m.Type,
		Description: m.Description,
		CreatedAt:   now(),
	})
	cp := *w
	return &cp, nil
}

func (r *walletRepo) ListTransactions(_ context.Context, userID int64, currency string, limit int) ([]*entities.WalletTransaction, error) {
	if limit <= 0 {
		limit = 100 // parity with the TiDB implementation's default
	}
	s := (*Store)(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*entities.WalletTransaction
	for i := len(s.txns) - 1; i >= 0; i-- {
		t := s.txns[i]
		if t.UserID != userID {
			continue
		}
		if currency != "" && t.Currency != currency {
			continue
		}
		cp := *t
		out = append(out, &cp)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

// ---- orders ----

type orderRepo Store

func (r *orderRepo) Create(_ context.Context, o *entities.Order) error {
	s := (*Store)(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.orderSeq++
	o.ID = s.orderSeq
	if o.CreatedAt.IsZero() {
		o.CreatedAt = now()
	}
	o.UpdatedAt = o.CreatedAt
	cp := *o
	s.orders[o.ID] = &cp
	return nil
}

func (r *orderRepo) Get(_ context.Context, id int64) (*entities.Order, error) {
	s := (*Store)(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	o, ok := s.orders[id]
	if !ok {
		return nil, repos.ErrNotFound
	}
	cp := *o
	return &cp, nil
}

func (r *orderRepo) Update(_ context.Context, o *entities.Order) error {
	s := (*Store)(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.orders[o.ID]; !ok {
		return repos.ErrNotFound
	}
	o.UpdatedAt = now()
	cp := *o
	s.orders[o.ID] = &cp
	return nil
}

func (r *orderRepo) List(_ context.Context, f repos.OrderFilter) ([]*entities.Order, error) {
	s := (*Store)(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*entities.Order
	for _, o := range s.orders {
		if f.UserID != 0 && o.UserID != f.UserID {
			continue
		}
		// OnlyOpen takes precedence over Status (same else-if semantics as the
		// TiDB implementation, keeping backends behaviorally identical).
		if f.OnlyOpen {
			if o.Status != entities.StatusActive {
				continue
			}
		} else if f.Status != "" && o.Status != f.Status {
			continue
		}
		if f.SrcCurrency != "" && o.SrcCurrency != f.SrcCurrency {
			continue
		}
		if f.DstCurrency != "" && o.DstCurrency != f.DstCurrency {
			continue
		}
		cp := *o
		out = append(out, &cp)
	}
	// newest first (descending id), matching Nobitex order listing.
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	if f.Limit > 0 && len(out) > f.Limit {
		out = out[:f.Limit]
	}
	return out, nil
}

// ---- trades ----

type tradeRepo Store

func (r *tradeRepo) Create(_ context.Context, t *entities.Trade) error {
	s := (*Store)(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tradeSeq++
	t.ID = s.tradeSeq
	if t.CreatedAt.IsZero() {
		t.CreatedAt = now()
	}
	cp := *t
	s.trades = append(s.trades, &cp)
	return nil
}

func (r *tradeRepo) List(_ context.Context, f repos.TradeFilter) ([]*entities.Trade, error) {
	s := (*Store)(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*entities.Trade
	for i := len(s.trades) - 1; i >= 0; i-- {
		t := s.trades[i]
		if f.UserID != 0 && t.UserID != f.UserID {
			continue
		}
		if f.OrderID != 0 && t.OrderID != f.OrderID {
			continue
		}
		if f.SrcCurrency != "" && t.SrcCurrency != f.SrcCurrency {
			continue
		}
		if f.DstCurrency != "" && t.DstCurrency != f.DstCurrency {
			continue
		}
		cp := *t
		out = append(out, &cp)
		if f.Limit > 0 && len(out) >= f.Limit {
			break
		}
	}
	return out, nil
}
