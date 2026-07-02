package middleware

import (
	"strconv"
	"strings"
	"time"

	"nobitex-exchange/internal/auth"
	"nobitex-exchange/internal/config"
	"nobitex-exchange/internal/repos"
	"nobitex-exchange/internal/transport/http/response"

	"github.com/gofiber/fiber/v3"
)

// userLocalsKey is the Fiber Locals key under which the authenticated user id is
// stored.
const userLocalsKey = "nx_user_id"

// Auth authenticates a request via either `Authorization: Token <t>` or the
// Ed25519 Nobitex-Key/Signature/Timestamp triple. On success it stores the user
// id in Locals; on failure it returns Nobitex's exact 401 body.
func Auth(store repos.Store, authCfg config.AuthConfig) fiber.Handler {
	return func(c fiber.Ctx) error {
		ctx := c.Context()

		// --- Token auth (DRF matches the "Token" keyword case-insensitively) ---
		if h := c.Get(fiber.HeaderAuthorization); h != "" {
			if len(h) > 6 && strings.EqualFold(h[:6], "token ") {
				token := strings.TrimSpace(h[6:])
				if token == "" {
					return response.Unauthorized(c)
				}
				uid, err := store.Tokens().GetUserID(ctx, token)
				if err != nil {
					return response.Unauthorized(c)
				}
				c.Locals(userLocalsKey, uid)
				return c.Next()
			}
			return response.Unauthorized(c)
		}

		// --- Ed25519 signature auth ---
		key := c.Get("Nobitex-Key")
		sig := c.Get("Nobitex-Signature")
		tsStr := c.Get("Nobitex-Timestamp")
		if key == "" || sig == "" || tsStr == "" {
			return response.Unauthorized(c)
		}
		ts, err := strconv.ParseInt(tsStr, 10, 64)
		if err != nil {
			return response.Unauthorized(c)
		}
		if tol := authCfg.TimestampToleranceSeconds; tol > 0 {
			if skew := time.Now().Unix() - ts; skew > tol || skew < -tol {
				return response.Unauthorized(c)
			}
		}
		apiKey, err := store.APIKeys().GetByPublicKey(ctx, key)
		if err != nil {
			return response.Unauthorized(c)
		}
		if !auth.Verify(key, sig, ts, c.Method(), c.Path(), c.Body()) {
			return response.Unauthorized(c)
		}
		c.Locals(userLocalsKey, apiKey.UserID)
		return c.Next()
	}
}

// UserID returns the authenticated user id set by Auth. It returns 0 if unset.
func UserID(c fiber.Ctx) int64 {
	if v, ok := c.Locals(userLocalsKey).(int64); ok {
		return v
	}
	return 0
}
