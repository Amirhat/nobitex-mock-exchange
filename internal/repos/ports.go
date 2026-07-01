// Package repos defines the persistence interfaces (ports) plus shared filter
// types. Two implementations satisfy Store: repos/tidb (full fidelity) and
// repos/memory (fallback + tests). The factory picks one based on connectivity.
package repos

import (
	"context"
	"errors"

	"nobitex-exchange/internal/domain/entities"

	"github.com/shopspring/decimal"
)

// ErrNotFound is returned by Get-style methods when a row is absent.
var ErrNotFound = errors.New("not found")

// ErrInsufficientBalance is returned by wallet mutations that would overdraw.
var ErrInsufficientBalance = errors.New("insufficient balance")

// Store aggregates the per-entity repositories and lifecycle.
type Store interface {
	Users() UserRepo
	Tokens() TokenRepo
	APIKeys() APIKeyRepo
	Wallets() WalletRepo
	Orders() OrderRepo
	Trades() TradeRepo
	Ping(ctx context.Context) error
	Close() error
	// Kind reports "tidb" or "memory" for logging/introspection.
	Kind() string
}

// UserRepo persists users.
type UserRepo interface {
	Create(ctx context.Context, u *entities.User) error // sets u.ID
	GetByID(ctx context.Context, id int64) (*entities.User, error)
	GetByUsername(ctx context.Context, username string) (*entities.User, error)
}

// TokenRepo persists bearer tokens.
type TokenRepo interface {
	Create(ctx context.Context, t *entities.Token) error
	// GetUserID resolves a token to its user id.
	GetUserID(ctx context.Context, token string) (int64, error)
}

// APIKeyRepo persists Ed25519 API keys.
type APIKeyRepo interface {
	Create(ctx context.Context, k *entities.APIKey) error // sets k.ID
	GetByPublicKey(ctx context.Context, publicKey string) (*entities.APIKey, error)
	ListByUser(ctx context.Context, userID int64) ([]*entities.APIKey, error)
	Delete(ctx context.Context, userID, id int64) error
}

// WalletRepo persists wallets and applies atomic balance mutations.
type WalletRepo interface {
	GetOrCreate(ctx context.Context, userID int64, currency string) (*entities.Wallet, error)
	Get(ctx context.Context, userID int64, currency string) (*entities.Wallet, error)
	List(ctx context.Context, userID int64) ([]*entities.Wallet, error)
	// Apply atomically adjusts available balance (balanceDelta) and blocked
	// balance (blockedDelta) for one wallet, records a ledger txn (Type/Desc),
	// and returns the updated wallet. It fails with ErrInsufficientBalance if the
	// result would make available balance or blocked balance negative.
	Apply(ctx context.Context, m WalletMutation) (*entities.Wallet, error)
	ListTransactions(ctx context.Context, userID int64, currency string, limit int) ([]*entities.WalletTransaction, error)
}

// WalletMutation describes an atomic balance change.
type WalletMutation struct {
	UserID       int64
	Currency     string
	BalanceDelta decimal.Decimal // change to total balance
	BlockedDelta decimal.Decimal // change to blocked balance
	Type         string
	Description  string
}

// OrderRepo persists orders.
type OrderRepo interface {
	Create(ctx context.Context, o *entities.Order) error // sets o.ID
	Get(ctx context.Context, id int64) (*entities.Order, error)
	Update(ctx context.Context, o *entities.Order) error
	List(ctx context.Context, f OrderFilter) ([]*entities.Order, error)
}

// OrderFilter filters order listings.
type OrderFilter struct {
	UserID      int64  // 0 = any
	Status      string // "" = any
	SrcCurrency string // "" = any
	DstCurrency string // "" = any
	OnlyOpen    bool   // status == Active
	Limit       int    // 0 = default
}

// TradeRepo persists trades.
type TradeRepo interface {
	Create(ctx context.Context, t *entities.Trade) error // sets t.ID
	List(ctx context.Context, f TradeFilter) ([]*entities.Trade, error)
}

// TradeFilter filters trade listings.
type TradeFilter struct {
	UserID      int64
	OrderID     int64
	SrcCurrency string
	DstCurrency string
	Limit       int
}
