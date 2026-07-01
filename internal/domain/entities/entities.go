// Package entities defines the persistent domain model shared across repos and
// services. Monetary fields are shopspring decimals in the canonical RIALS form
// (10x Toman for rial markets); repos serialise them as compact strings.
package entities

import (
	"time"

	"github.com/shopspring/decimal"
)

// Order side.
const (
	SideBuy  = "buy"
	SideSell = "sell"
)

// Order execution type (Nobitex CamelCase, as returned in responses).
const (
	ExecutionMarket     = "Market"
	ExecutionLimit      = "Limit"
	ExecutionStopMarket = "StopMarket"
	ExecutionStopLimit  = "StopLimit"
)

// Order status (Nobitex CamelCase).
const (
	StatusActive   = "Active"
	StatusDone     = "Done"
	StatusCanceled = "Canceled"
)

// Wallet transaction types.
const (
	TxnDeposit    = "deposit"
	TxnWithdraw   = "withdraw"
	TxnTrade      = "trade"
	TxnFee        = "fee"
	TxnReserve    = "reserve"
	TxnRelease    = "release"
	TxnManualIncr = "manual-increase"
	TxnManualDecr = "manual-decrease"
)

// User is a mock exchange user.
type User struct {
	ID        int64
	UID       string // uuid, exposed in profile
	Username  string
	Email     string
	Level     int // Nobitex verification level (e.g. 44)
	CreatedAt time.Time
}

// Token is a bearer token for `Authorization: Token <token>`.
type Token struct {
	Token     string
	UserID    int64
	CreatedAt time.Time
}

// APIKey binds an Ed25519 public key to a user for signature auth.
type APIKey struct {
	ID          int64
	UserID      int64
	PublicKey   string // URL-base64 of the 32-byte Ed25519 public key
	Label       string
	Permissions string // comma-separated (e.g. "trade,read")
	CreatedAt   time.Time
}

// Wallet holds a user's balance for one currency (canonical rials for rls).
type Wallet struct {
	ID        int64
	UserID    int64
	Currency  string // lowercase: btc, usdt, rls
	Balance   decimal.Decimal
	Blocked   decimal.Decimal
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Active returns the available (unblocked) balance.
func (w Wallet) Active() decimal.Decimal { return w.Balance.Sub(w.Blocked) }

// WalletTransaction is a ledger entry against a wallet.
type WalletTransaction struct {
	ID          int64
	WalletID    int64
	UserID      int64
	Currency    string
	Amount      decimal.Decimal // signed
	Balance     decimal.Decimal // balance after
	Type        string
	Description string
	CreatedAt   time.Time
}

// Order is a spot order.
type Order struct {
	ID              int64
	UserID          int64
	ClientOrderID   string
	Type            string // buy | sell
	Execution       string // Market | Limit | StopMarket | StopLimit
	SrcCurrency     string // base, lowercase
	DstCurrency     string // quote, lowercase (rls | usdt)
	Price           decimal.Decimal
	StopPrice       decimal.Decimal // param1
	Amount          decimal.Decimal
	MatchedAmount   decimal.Decimal
	AveragePrice    decimal.Decimal
	Fee             decimal.Decimal
	TotalPrice      decimal.Decimal // matched notional (matched * avg)
	TotalOrderPrice decimal.Decimal // ordered notional (amount * price)
	Status          string          // Active | Done | Canceled
	Partial         bool
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// IsMarket reports a market/stop-market execution (price rendered as "market").
func (o Order) IsMarket() bool {
	return o.Execution == ExecutionMarket || o.Execution == ExecutionStopMarket
}

// IsStop reports a stop order (trigger on stop price).
func (o Order) IsStop() bool {
	return o.Execution == ExecutionStopMarket || o.Execution == ExecutionStopLimit
}

// Unmatched returns the remaining unfilled amount.
func (o Order) Unmatched() decimal.Decimal { return o.Amount.Sub(o.MatchedAmount) }

// Trade is an executed fill belonging to an order/user.
type Trade struct {
	ID          int64
	OrderID     int64
	UserID      int64
	SrcCurrency string
	DstCurrency string
	Type        string // buy | sell
	Price       decimal.Decimal
	Amount      decimal.Decimal
	Total       decimal.Decimal
	Fee         decimal.Decimal
	FeeCurrency string
	IsMaker     bool
	CreatedAt   time.Time
}
