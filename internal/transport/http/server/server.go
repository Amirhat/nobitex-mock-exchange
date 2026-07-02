// Package server constructs the Fiber HTTP server with the standard middleware
// stack and Nobitex-shaped error handling.
package server

import (
	"context"
	"time"

	"nobitex-exchange/internal/config"
	"nobitex-exchange/internal/transport/http/middleware"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/recover"
	"go.uber.org/zap"
)

// Server wraps the Fiber app and its lifecycle.
type Server struct {
	App    *fiber.App
	cfg    config.ServerConfig
	logger *zap.Logger
}

// New builds the Fiber app with recover + request-logging middleware and a
// Nobitex-shaped error handler. Routes are registered separately by callers.
func New(cfg *config.Config, logger *zap.Logger) *Server {
	app := fiber.New(fiber.Config{
		AppName:      "nobitex-exchange",
		ReadTimeout:  cfg.Server.ReadTimeout,
		WriteTimeout: cfg.Server.WriteTimeout,
		// Without IdleTimeout, fasthttp keeps idle keepalive connections open
		// and graceful shutdown always burns its full timeout.
		IdleTimeout:  65 * time.Second,
		ErrorHandler: errorHandler(logger),
	})

	app.Use(recover.New())
	app.Use(middleware.RequestLogger(logger, cfg.Server.LogBodies))

	return &Server{App: app, cfg: cfg.Server, logger: logger}
}

// RegisterNotFound installs the fallback that mimics real Nobitex's Django HTML
// 404 for unknown routes. Call this AFTER all real routes are registered.
func (s *Server) RegisterNotFound() {
	s.App.Use(func(c fiber.Ctx) error {
		c.Set(fiber.HeaderContentType, fiber.MIMETextHTMLCharsetUTF8)
		return c.Status(fiber.StatusNotFound).SendString(notFoundHTML)
	})
}

// Start begins listening (blocking).
func (s *Server) Start() error {
	return s.App.Listen(s.cfg.Addr(), fiber.ListenConfig{DisableStartupMessage: true})
}

// Shutdown gracefully drains in-flight requests.
func (s *Server) Shutdown(ctx context.Context) error {
	return s.App.ShutdownWithContext(ctx)
}

// errorHandler converts any handler-returned error into the Nobitex failed
// envelope so unexpected panics/errors never leak Fiber's default HTML.
func errorHandler(logger *zap.Logger) fiber.ErrorHandler {
	return func(c fiber.Ctx, err error) error {
		code := fiber.StatusInternalServerError
		if fe, ok := err.(*fiber.Error); ok {
			code = fe.Code
		}
		logger.Error("unhandled error", zap.String("path", c.Path()), zap.Error(err))
		return c.Status(code).JSON(fiber.Map{
			"status":  "failed",
			"code":    "InternalError",
			"message": err.Error(),
		})
	}
}

const notFoundHTML = `<!doctype html>
<html lang="en">
<head>
  <title>Not Found</title>
</head>
<body>
  <h1>Not Found</h1><p>The requested resource was not found on this server.</p>
</body>
</html>`
