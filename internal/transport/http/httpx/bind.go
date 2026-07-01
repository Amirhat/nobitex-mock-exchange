// Package httpx holds small HTTP helpers shared across handlers.
package httpx

import (
	"encoding/json"

	"github.com/gofiber/fiber/v3"
)

// BindJSON unmarshals the raw request body as JSON regardless of Content-Type
// (real Nobitex clients send application/json, but tolerating a missing header
// matches the old stub and is friendlier to curl/tests). An empty body is a
// no-op, not an error.
func BindJSON(c fiber.Ctx, v any) error {
	body := c.Body()
	if len(body) == 0 {
		return nil
	}
	return json.Unmarshal(body, v)
}
