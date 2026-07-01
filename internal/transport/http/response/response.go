// Package response centralises the Nobitex wire envelopes so every handler
// emits byte-identical success/error shapes.
//
// Real Nobitex conventions (validated against the live API):
//   - success:            {"status":"ok", ...}
//   - business error 4xx: {"status":"failed","code":"<Code>","message":"<msg>"}
//   - unauthenticated:    HTTP 401 {"detail":"اطلاعات برای اعتبارسنجی ارسال نشده است."}
package response

import "github.com/gofiber/fiber/v3"

// unauthenticatedDetail is the exact body real Nobitex returns for a missing /
// invalid credential (Persian: "authentication credentials were not provided").
const unauthenticatedDetail = "اطلاعات برای اعتبارسنجی ارسال نشده است."

// OK writes a 200 success envelope, injecting status:"ok" into extra.
// Pass nil for a bare {"status":"ok"}.
func OK(c fiber.Ctx, extra fiber.Map) error {
	if extra == nil {
		extra = fiber.Map{}
	}
	extra["status"] = "ok"
	return c.Status(fiber.StatusOK).JSON(extra)
}

// Fail writes a business-error envelope with the given HTTP status.
func Fail(c fiber.Ctx, httpStatus int, code, message string) error {
	if message == "" {
		message = code
	}
	return c.Status(httpStatus).JSON(fiber.Map{
		"status":  "failed",
		"code":    code,
		"message": message,
	})
}

// BadRequest is a 400 business error.
func BadRequest(c fiber.Ctx, code, message string) error {
	return Fail(c, fiber.StatusBadRequest, code, message)
}

// NotFound is a 404 business error.
func NotFound(c fiber.Ctx, code, message string) error {
	return Fail(c, fiber.StatusNotFound, code, message)
}

// Unauthorized replicates Nobitex's 401 detail body (used when auth is missing
// or malformed).
func Unauthorized(c fiber.Ctx) error {
	return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"detail": unauthenticatedDetail})
}
