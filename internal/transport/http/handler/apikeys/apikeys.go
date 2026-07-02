// Package apikeys exposes authenticated Ed25519 API-key management. Real
// Nobitex nests these under the account settings API; paths here are a
// best-effort stand-in (routexec does not call them). The private seed is
// returned ONCE at generation time and never stored.
package apikeys

import (
	"strconv"

	"nobitex-exchange/internal/auth"
	"nobitex-exchange/internal/domain/entities"
	"nobitex-exchange/internal/repos"
	"nobitex-exchange/internal/transport/http/httpx"
	"nobitex-exchange/internal/transport/http/middleware"
	"nobitex-exchange/internal/transport/http/response"

	"github.com/gofiber/fiber/v3"
)

// Handler serves API-key management.
type Handler struct {
	store repos.Store
}

// New builds the handler.
func New(store repos.Store) *Handler { return &Handler{store: store} }

// Register mounts the routes, guarded by authMw.
func (h *Handler) Register(r fiber.Router, authMw fiber.Handler) {
	g := r.Group("/users/api-keys")
	g.Post("/generate", authMw, h.generate)
	g.Get("/list", authMw, h.list)
	g.Post("/delete", authMw, h.delete)
}

type generateReq struct {
	Label       string `json:"label"`
	Permissions string `json:"permissions"`
}

func (h *Handler) generate(c fiber.Ctx) error {
	ctx := c.Context()
	userID := middleware.UserID(c)
	var req generateReq
	_ = httpx.BindJSON(c, &req)
	if req.Permissions == "" {
		req.Permissions = "trade,read"
	}
	kp, err := auth.GenerateKeypair()
	if err != nil {
		return response.Fail(c, fiber.StatusInternalServerError, "InternalError", err.Error())
	}
	k := &entities.APIKey{UserID: userID, PublicKey: kp.PublicKey, Label: req.Label, Permissions: req.Permissions}
	if err := h.store.APIKeys().Create(ctx, k); err != nil {
		return response.BadRequest(c, "CreateAPIKeyFailed", err.Error())
	}
	return response.OK(c, fiber.Map{
		"apiKey":      kp.PublicKey,
		"secretKey":   kp.PrivateKey,
		"label":       k.Label,
		"permissions": k.Permissions,
	})
}

func (h *Handler) list(c fiber.Ctx) error {
	ctx := c.Context()
	userID := middleware.UserID(c)
	keys, err := h.store.APIKeys().ListByUser(ctx, userID)
	if err != nil {
		return response.BadRequest(c, "ListFailed", err.Error())
	}
	out := make([]fiber.Map, 0, len(keys))
	for _, k := range keys {
		out = append(out, fiber.Map{
			"id":          k.ID,
			"apiKey":      k.PublicKey,
			"label":       k.Label,
			"permissions": k.Permissions,
			"createdAt":   k.CreatedAt.UTC().Format("2006-01-02T15:04:05.999999-07:00"),
		})
	}
	return response.OK(c, fiber.Map{"apiKeys": out})
}

type deleteReq struct {
	ID int64 `json:"id"`
}

func (h *Handler) delete(c fiber.Ctx) error {
	ctx := c.Context()
	userID := middleware.UserID(c)
	var req deleteReq
	if err := httpx.BindJSON(c, &req); err != nil || req.ID == 0 {
		return response.BadRequest(c, "InvalidID", "id is required")
	}
	if err := h.store.APIKeys().Delete(ctx, userID, req.ID); err != nil {
		return response.NotFound(c, "APIKeyNotFound", "api key not found")
	}
	return response.OK(c, fiber.Map{"deleted": strconv.FormatInt(req.ID, 10)})
}
