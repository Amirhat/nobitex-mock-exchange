// Package middleware holds Fiber middlewares (request logging, auth).
package middleware

import (
	"time"

	"github.com/gofiber/fiber/v3"
	"go.uber.org/zap"
)

// RequestLogger logs every request the way the original stub did — method, path,
// auth header and (optionally) request/response bodies — so operators can trace
// exactly what an integration is doing against the mock.
func RequestLogger(logger *zap.Logger, logBodies bool) fiber.Handler {
	log := logger.With(zap.String("component", "http"))
	return func(c fiber.Ctx) error {
		start := time.Now()

		var reqBody string
		if logBodies {
			reqBody = string(c.Body())
		}

		err := c.Next()

		fields := []zap.Field{
			zap.String("method", c.Method()),
			zap.String("path", c.Path()),
			zap.Int("status", c.Response().StatusCode()),
			zap.Duration("latency", time.Since(start)),
			zap.String("auth", authPreview(c)),
		}
		if logBodies {
			fields = append(fields,
				zap.String("req", reqBody),
				zap.String("resp", string(c.Response().Body())),
			)
		}
		log.Info("request", fields...)
		return err
	}
}

// authPreview names the auth mechanism present without logging any credential
// material (tokens must never reach the logs, even truncated).
func authPreview(c fiber.Ctx) string {
	if c.Get(fiber.HeaderAuthorization) != "" {
		return "Token"
	}
	if c.Get("Nobitex-Key") != "" {
		return "Nobitex-Key"
	}
	return "-"
}
