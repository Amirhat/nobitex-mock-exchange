// Package swagger serves the OpenAPI spec from disk and a Swagger UI page.
// These routes are NOT part of the real Nobitex API; they exist for local
// development and integration-test discovery.
package swagger

import (
	"os"

	"github.com/gofiber/fiber/v3"
)

// DefaultSpecPath is where the spec lives relative to the working directory
// (and where the Docker image copies it).
const DefaultSpecPath = "./api/openapi/swagger.yaml"

// Handler serves the Swagger UI and spec.
type Handler struct {
	specPath string
}

// New builds the swagger handler. An empty specPath falls back to
// DefaultSpecPath.
func New(specPath string) *Handler {
	if specPath == "" {
		specPath = DefaultSpecPath
	}
	return &Handler{specPath: specPath}
}

// Register mounts /swagger (UI) and /swagger/swagger.yaml (spec).
func (h *Handler) Register(r fiber.Router) {
	r.Get("/swagger", h.ui)
	r.Get("/swagger/", h.ui)
	r.Get("/swagger/swagger.yaml", h.spec)
}

func (h *Handler) ui(c fiber.Ctx) error {
	c.Set(fiber.HeaderContentType, fiber.MIMETextHTMLCharsetUTF8)
	return c.SendString(uiHTML)
}

// spec reads the file per request so a replaced spec is picked up without a
// restart.
func (h *Handler) spec(c fiber.Ctx) error {
	b, err := os.ReadFile(h.specPath)
	if err != nil {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{
			"status":  "failed",
			"code":    "SpecNotFound",
			"message": "openapi spec not found at " + h.specPath,
		})
	}
	c.Set(fiber.HeaderContentType, "application/yaml; charset=utf-8")
	return c.Send(b)
}

// uiHTML loads Swagger UI from the unpkg CDN and points it at the spec route.
// Requires internet access in the browser (not in this server).
const uiHTML = `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>Nobitex Mock Exchange — API Docs</title>
  <link rel="stylesheet" href="https://unpkg.com/swagger-ui-dist@5/swagger-ui.css">
</head>
<body>
  <div id="swagger-ui"></div>
  <script src="https://unpkg.com/swagger-ui-dist@5/swagger-ui-bundle.js"></script>
  <script>
    window.onload = () => {
      window.ui = SwaggerUIBundle({
        url: "/swagger/swagger.yaml",
        dom_id: "#swagger-ui",
        presets: [SwaggerUIBundle.presets.apis],
        layout: "BaseLayout",
        deepLinking: true,
        tryItOutEnabled: true,
      });
    };
  </script>
</body>
</html>`
