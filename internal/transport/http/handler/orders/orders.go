// Package orders serves the authenticated spot-trading endpoints, byte-shaped to
// match real Nobitex and consumed by routexec.
package orders

import (
	"errors"
	"strings"

	"nobitex-exchange/internal/domain/entities"
	"nobitex-exchange/internal/domain/symbols"
	"nobitex-exchange/internal/repos"
	"nobitex-exchange/internal/trading"
	"nobitex-exchange/internal/transport/http/httpx"
	"nobitex-exchange/internal/transport/http/middleware"
	"nobitex-exchange/internal/transport/http/response"

	"github.com/gofiber/fiber/v3"
)

// Handler serves trading endpoints.
type Handler struct {
	svc *trading.Service
}

// New builds the handler.
func New(svc *trading.Service) *Handler { return &Handler{svc: svc} }

// Register mounts the routes, guarded by authMw.
func (h *Handler) Register(r fiber.Router, authMw fiber.Handler) {
	r.Post("/market/orders/add", authMw, h.add)
	r.Post("/market/orders/status", authMw, h.status)
	r.Post("/market/orders/list", authMw, h.list)
	r.Get("/market/orders/list", authMw, h.list)
	r.Post("/market/orders/update-status", authMw, h.updateStatus)
	r.Post("/market/orders/cancel-old", authMw, h.cancelOld)
	r.Post("/market/trades/list", authMw, h.tradesList)
	r.Get("/market/trades/list", authMw, h.tradesList)
}

type addReq struct {
	Type          string `json:"type"`
	Execution     string `json:"execution"`
	SrcCurrency   string `json:"srcCurrency"`
	DstCurrency   string `json:"dstCurrency"`
	Amount        string `json:"amount"`
	Price         string `json:"price"`
	StopPrice     string `json:"stopPrice"`
	Param1        string `json:"param1"`
	ClientOrderID string `json:"clientOrderId"`
}

func (h *Handler) add(c fiber.Ctx) error {
	var req addReq
	if err := httpx.BindJSON(c, &req); err != nil {
		return response.BadRequest(c, "ParseError", err.Error())
	}
	stop := req.StopPrice
	if stop == "" {
		stop = req.Param1
	}
	if req.Execution == "" {
		req.Execution = "limit"
	}
	order, perr := h.svc.PlaceOrder(c.Context(), trading.PlaceRequest{
		UserID:        middleware.UserID(c),
		Type:          strings.ToLower(req.Type),
		Execution:     strings.ToLower(req.Execution),
		SrcCurrency:   req.SrcCurrency,
		DstCurrency:   req.DstCurrency,
		Price:         req.Price,
		StopPrice:     stop,
		Amount:        req.Amount,
		ClientOrderID: req.ClientOrderID,
	})
	if perr != nil {
		return response.Fail(c, perr.HTTP, perr.Code, perr.Message)
	}
	return response.OK(c, fiber.Map{"order": orderJSON(order)})
}

type statusReq struct {
	ID int64 `json:"id"`
}

func (h *Handler) status(c fiber.Ctx) error {
	var req statusReq
	if err := httpx.BindJSON(c, &req); err != nil {
		return response.BadRequest(c, "ParseError", err.Error())
	}
	o, err := h.svc.GetOrder(c.Context(), middleware.UserID(c), req.ID)
	if errors.Is(err, repos.ErrNotFound) {
		return response.NotFound(c, "OrderNotFound", "order not found")
	}
	if err != nil {
		return response.Fail(c, fiber.StatusInternalServerError, "InternalError", err.Error())
	}
	return response.OK(c, fiber.Map{"order": orderJSON(o)})
}

func (h *Handler) list(c fiber.Ctx) error {
	userID := middleware.UserID(c)
	statusFilter := firstNonEmpty(c.Query("status"), bodyField(c, "status"))
	src := firstNonEmpty(c.Query("srcCurrency"), bodyField(c, "srcCurrency"))
	dst := firstNonEmpty(c.Query("dstCurrency"), bodyField(c, "dstCurrency"))

	f := repos.OrderFilter{UserID: userID, Limit: 100}
	switch strings.ToLower(statusFilter) {
	case "open", "active", "undone":
		f.OnlyOpen = true
	case "done":
		f.Status = entities.StatusDone
	case "close", "canceled", "cancelled":
		f.Status = entities.StatusCanceled
	}
	if src != "" {
		f.SrcCurrency = symbols.NormalizeCurrency(src)
	}
	if dst != "" {
		f.DstCurrency = symbols.NormalizeCurrency(dst)
	}
	list, err := h.svc.ListOrders(c.Context(), f)
	if err != nil {
		return response.BadRequest(c, "ListFailed", err.Error())
	}
	out := make([]fiber.Map, 0, len(list))
	for _, o := range list {
		out = append(out, orderJSON(o))
	}
	return response.OK(c, fiber.Map{"orders": out})
}

type updateStatusReq struct {
	Order  int64  `json:"order"`
	Status string `json:"status"`
}

func (h *Handler) updateStatus(c fiber.Ctx) error {
	var req updateStatusReq
	if err := httpx.BindJSON(c, &req); err != nil {
		return response.BadRequest(c, "ParseError", err.Error())
	}
	switch strings.ToLower(req.Status) {
	case "canceled", "cancelled":
		_, perr := h.svc.Cancel(c.Context(), middleware.UserID(c), req.Order)
		if perr != nil {
			return response.Fail(c, perr.HTTP, perr.Code, perr.Message)
		}
		// Real Nobitex includes updatedStatus; routexec only checks status.
		return response.OK(c, fiber.Map{"updatedStatus": "Canceled"})
	default:
		return response.BadRequest(c, "InvalidOrderStatus", "unsupported status "+req.Status)
	}
}

type cancelOldReq struct {
	SrcCurrency string `json:"srcCurrency"`
	DstCurrency string `json:"dstCurrency"`
}

func (h *Handler) cancelOld(c fiber.Ctx) error {
	var req cancelOldReq
	_ = httpx.BindJSON(c, &req)
	n, err := h.svc.MassCancel(c.Context(), middleware.UserID(c), req.SrcCurrency, req.DstCurrency)
	if err != nil {
		return response.BadRequest(c, "MassCancelFailed", err.Error())
	}
	return response.OK(c, fiber.Map{"canceledCount": n})
}

func (h *Handler) tradesList(c fiber.Ctx) error {
	userID := middleware.UserID(c)
	src := firstNonEmpty(c.Query("srcCurrency"), bodyField(c, "srcCurrency"))
	dst := firstNonEmpty(c.Query("dstCurrency"), bodyField(c, "dstCurrency"))
	f := repos.TradeFilter{UserID: userID, Limit: 100}
	if src != "" {
		f.SrcCurrency = symbols.NormalizeCurrency(src)
	}
	if dst != "" {
		f.DstCurrency = symbols.NormalizeCurrency(dst)
	}
	list, err := h.svc.ListTrades(c.Context(), f)
	if err != nil {
		return response.BadRequest(c, "ListFailed", err.Error())
	}
	out := make([]fiber.Map, 0, len(list))
	for _, t := range list {
		out = append(out, tradeJSON(t))
	}
	return response.OK(c, fiber.Map{"trades": out})
}

// ---- small helpers ----

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// bodyField pulls a single string field from a JSON body without consuming it
// for later handlers (used for POST list/trades filters).
func bodyField(c fiber.Ctx, name string) string {
	var m map[string]any
	if err := httpx.BindJSON(c, &m); err != nil {
		return ""
	}
	if v, ok := m[name]; ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}
