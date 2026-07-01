// Package users serves the authenticated user-data endpoints (profile, wallets,
// balances, wallet transactions), byte-shaped to match real Nobitex.
package users

import (
	"strconv"

	"nobitex-exchange/internal/domain/money"
	"nobitex-exchange/internal/domain/symbols"
	"nobitex-exchange/internal/repos"
	"nobitex-exchange/internal/transport/http/httpx"
	"nobitex-exchange/internal/transport/http/middleware"
	"nobitex-exchange/internal/transport/http/response"

	"github.com/gofiber/fiber/v3"
)

const nobitexTime = "2006-01-02T15:04:05.999999-07:00"

// Handler serves user-data endpoints.
type Handler struct {
	store repos.Store
}

// New builds the handler.
func New(store repos.Store) *Handler { return &Handler{store: store} }

// Register mounts the routes, guarded by authMw.
func (h *Handler) Register(r fiber.Router, authMw fiber.Handler) {
	r.Get("/users/profile", authMw, h.profile)
	r.Get("/users/wallets/list", authMw, h.walletsList)
	r.Post("/users/wallets/balance", authMw, h.walletBalance)
	r.Get("/users/wallets/transactions/list", authMw, h.walletTransactions)
	r.Post("/users/wallets/transactions/list", authMw, h.walletTransactions)
}

func (h *Handler) profile(c fiber.Ctx) error {
	u, err := h.store.Users().GetByID(c.Context(), middleware.UserID(c))
	if err != nil {
		return response.Unauthorized(c)
	}
	return response.OK(c, fiber.Map{"profile": fiber.Map{
		"id":              u.ID,
		"username":        u.Username,
		"email":           u.Email,
		"level":           u.Level,
		"nickname":        u.Username,
		"emailConfirmed":  true,
		"mobileConfirmed": true,
		"options":         fiber.Map{},
		"verifications":   fiber.Map{"email": true, "mobile": true, "identity": true},
		"pnlTransparency": false,
		"userType":        "Level" + strconv.Itoa(u.Level),
	}})
}

func (h *Handler) walletsList(c fiber.Ctx) error {
	wallets, err := h.store.Wallets().List(c.Context(), middleware.UserID(c))
	if err != nil {
		return response.BadRequest(c, "ListFailed", err.Error())
	}
	out := make([]fiber.Map, 0, len(wallets))
	for _, w := range wallets {
		out = append(out, fiber.Map{
			"currency":       w.Currency,
			"balance":        money.String(w.Balance),
			"blockedBalance": money.String(w.Blocked),
			"activeBalance":  money.String(w.Active()),
		})
	}
	return response.OK(c, fiber.Map{"wallets": out})
}

type balanceReq struct {
	Currency string `json:"currency"`
}

func (h *Handler) walletBalance(c fiber.Ctx) error {
	var req balanceReq
	_ = httpx.BindJSON(c, &req)
	currency := symbols.NormalizeCurrency(req.Currency)
	if !symbols.IsCurrency(currency) {
		return response.BadRequest(c, "InvalidCurrency", "The symbol \""+req.Currency+"\" is not a valid currency.")
	}
	w, err := h.store.Wallets().GetOrCreate(c.Context(), middleware.UserID(c), currency)
	if err != nil {
		return response.BadRequest(c, "BalanceFailed", err.Error())
	}
	return response.OK(c, fiber.Map{
		"balance":        money.String(w.Balance),
		"blockedBalance": money.String(w.Blocked),
		"activeBalance":  money.String(w.Active()),
	})
}

func (h *Handler) walletTransactions(c fiber.Ctx) error {
	currency := symbols.NormalizeCurrency(c.Query("currency"))
	txns, err := h.store.Wallets().ListTransactions(c.Context(), middleware.UserID(c), currency, 100)
	if err != nil {
		return response.BadRequest(c, "ListFailed", err.Error())
	}
	out := make([]fiber.Map, 0, len(txns))
	for _, t := range txns {
		out = append(out, fiber.Map{
			"id":          t.ID,
			"currency":    t.Currency,
			"amount":      money.String(t.Amount),
			"balance":     money.String(t.Balance),
			"type":        t.Type,
			"description": t.Description,
			"created_at":  t.CreatedAt.UTC().Format(nobitexTime),
		})
	}
	return response.OK(c, fiber.Map{"transactions": out})
}
