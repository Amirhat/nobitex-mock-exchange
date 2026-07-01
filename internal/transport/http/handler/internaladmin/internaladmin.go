// Package internaladmin exposes unauthenticated /internal/* endpoints for
// tests and local development: create users, mint Ed25519 keypairs and tokens,
// and top up / draw down balances. These are NOT part of the real Nobitex API.
//
// Monetary amounts are in the canonical stored unit — for rial (Toman) markets
// that means RIALS (10x Toman), consistent with every non-OHLCV field.
package internaladmin

import (
	"errors"
	"strconv"

	"nobitex-exchange/internal/auth"
	"nobitex-exchange/internal/domain/entities"
	"nobitex-exchange/internal/domain/money"
	"nobitex-exchange/internal/domain/symbols"
	"nobitex-exchange/internal/repos"
	"nobitex-exchange/internal/transport/http/httpx"
	"nobitex-exchange/internal/transport/http/response"

	"github.com/gofiber/fiber/v3"
)

// Handler serves the internal admin endpoints.
type Handler struct {
	store repos.Store
}

// New builds the handler.
func New(store repos.Store) *Handler { return &Handler{store: store} }

// Register mounts the routes under /internal.
func (h *Handler) Register(r fiber.Router) {
	g := r.Group("/internal")
	g.Post("/users", h.createUser)
	g.Post("/users/:id/keypair", h.genKeypair)
	g.Post("/users/:id/token", h.genToken)
	g.Post("/wallets/increase", h.increase)
	g.Post("/wallets/decrease", h.decrease)
}

type createUserReq struct {
	Username string `json:"username"`
	Email    string `json:"email"`
	Level    int    `json:"level"`
}

func (h *Handler) createUser(c fiber.Ctx) error {
	ctx := c.Context()
	var req createUserReq
	_ = httpx.BindJSON(c, &req)

	uid, err := auth.NewUID()
	if err != nil {
		return response.Fail(c, fiber.StatusInternalServerError, "InternalError", err.Error())
	}
	if req.Username == "" {
		req.Username = "user_" + uid[:8]
	}
	if req.Level == 0 {
		req.Level = 44
	}
	u := &entities.User{UID: uid, Username: req.Username, Email: req.Email, Level: req.Level}
	if err := h.store.Users().Create(ctx, u); err != nil {
		return response.BadRequest(c, "CreateUserFailed", err.Error())
	}
	return response.OK(c, fiber.Map{"user": fiber.Map{
		"id":       u.ID,
		"uid":      u.UID,
		"username": u.Username,
		"email":    u.Email,
		"level":    u.Level,
	}})
}

func (h *Handler) genKeypair(c fiber.Ctx) error {
	ctx := c.Context()
	uid, err := h.userIDParam(c)
	if err != nil {
		return response.BadRequest(c, "InvalidUserID", err.Error())
	}
	if _, err := h.store.Users().GetByID(ctx, uid); err != nil {
		return response.NotFound(c, "UserNotFound", "user not found")
	}
	kp, err := auth.GenerateKeypair()
	if err != nil {
		return response.Fail(c, fiber.StatusInternalServerError, "InternalError", err.Error())
	}
	k := &entities.APIKey{UserID: uid, PublicKey: kp.PublicKey, Label: "internal", Permissions: "trade,read"}
	if err := h.store.APIKeys().Create(ctx, k); err != nil {
		return response.BadRequest(c, "CreateAPIKeyFailed", err.Error())
	}
	// publicKey -> routexec api_key ; privateKey (seed) -> routexec secret_key.
	return response.OK(c, fiber.Map{
		"userId":     uid,
		"publicKey":  kp.PublicKey,
		"privateKey": kp.PrivateKey,
	})
}

func (h *Handler) genToken(c fiber.Ctx) error {
	ctx := c.Context()
	uid, err := h.userIDParam(c)
	if err != nil {
		return response.BadRequest(c, "InvalidUserID", err.Error())
	}
	if _, err := h.store.Users().GetByID(ctx, uid); err != nil {
		return response.NotFound(c, "UserNotFound", "user not found")
	}
	token, err := auth.GenerateToken()
	if err != nil {
		return response.Fail(c, fiber.StatusInternalServerError, "InternalError", err.Error())
	}
	if err := h.store.Tokens().Create(ctx, &entities.Token{Token: token, UserID: uid}); err != nil {
		return response.BadRequest(c, "CreateTokenFailed", err.Error())
	}
	return response.OK(c, fiber.Map{"token": token, "userId": uid})
}

type balanceReq struct {
	User     int64  `json:"user"`
	Currency string `json:"currency"`
	Amount   string `json:"amount"`
}

func (h *Handler) increase(c fiber.Ctx) error { return h.adjust(c, +1) }
func (h *Handler) decrease(c fiber.Ctx) error { return h.adjust(c, -1) }

func (h *Handler) adjust(c fiber.Ctx, sign int) error {
	ctx := c.Context()
	var req balanceReq
	if err := httpx.BindJSON(c, &req); err != nil {
		return response.BadRequest(c, "ParseError", err.Error())
	}
	if req.User == 0 {
		return response.BadRequest(c, "InvalidUserID", "user is required")
	}
	currency := symbols.NormalizeCurrency(req.Currency)
	if !symbols.IsCurrency(currency) {
		return response.BadRequest(c, "InvalidCurrency", "unknown currency "+req.Currency)
	}
	amount, err := money.FromString(req.Amount)
	if err != nil || !amount.IsPositive() {
		return response.BadRequest(c, "InvalidAmount", "amount must be a positive decimal")
	}
	delta := amount
	txnType := entities.TxnManualIncr
	if sign < 0 {
		delta = amount.Neg()
		txnType = entities.TxnManualDecr
	}
	w, err := h.store.Wallets().Apply(ctx, repos.WalletMutation{
		UserID:       req.User,
		Currency:     currency,
		BalanceDelta: delta,
		Type:         txnType,
		Description:  "admin " + txnType,
	})
	if errors.Is(err, repos.ErrInsufficientBalance) {
		return response.BadRequest(c, "InsufficientBalance", "balance too low")
	}
	if err != nil {
		return response.BadRequest(c, "AdjustFailed", err.Error())
	}
	return response.OK(c, fiber.Map{"wallet": fiber.Map{
		"currency":       w.Currency,
		"balance":        money.String(w.Balance),
		"blockedBalance": money.String(w.Blocked),
		"activeBalance":  money.String(w.Active()),
	}})
}

func (h *Handler) userIDParam(c fiber.Ctx) (int64, error) {
	return strconv.ParseInt(c.Params("id"), 10, 64)
}
