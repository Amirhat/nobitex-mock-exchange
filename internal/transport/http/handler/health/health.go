// Package health exposes a liveness endpoint.
package health

import (
	"nobitex-exchange/internal/transport/http/response"

	"github.com/gofiber/fiber/v3"
)

// Handler serves health checks.
type Handler struct{}

// New builds the health handler.
func New() *Handler { return &Handler{} }

// Register mounts the health routes. /health/live and /health/ready match the
// house convention probed by local-dev/scripts/svc.sh.
func (h *Handler) Register(r fiber.Router) {
	r.Get("/check", h.check)
	r.Get("/health/live", h.live)
	r.Get("/health/ready", h.live)
}

func (h *Handler) check(c fiber.Ctx) error {
	return response.OK(c, fiber.Map{"service": "nobitex-exchange"})
}

func (h *Handler) live(c fiber.Ctx) error {
	return c.JSON(fiber.Map{"status": "ok"})
}
