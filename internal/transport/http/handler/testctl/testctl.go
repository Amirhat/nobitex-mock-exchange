// Package testctl serves the /_test/* control plane used by the cross-service
// e2e suite to make this mock produce failure shapes on demand.
//
// Register is a NO-OP when the registry is nil (i.e. ENABLE_TEST_CONTROL was not
// set). The router is not mounted, so /_test/next-order falls through to the
// server's Nobitex-shaped 404 — it does not answer 403, because a 403 tells a
// caller the control plane is there.
package testctl

import (
	"nobitex-exchange/internal/domain/symbols"
	"nobitex-exchange/internal/testctl"
	"nobitex-exchange/internal/transport/http/httpx"
	"nobitex-exchange/internal/transport/http/response"

	"github.com/gofiber/fiber/v3"
	"github.com/shopspring/decimal"
)

// Handler serves the control endpoints.
type Handler struct {
	reg *testctl.Registry
}

// New builds the handler over a registry. A nil registry means disabled.
func New(reg *testctl.Registry) *Handler { return &Handler{reg: reg} }

// Register mounts /_test/* — but only when the registry exists. This is the
// single place the "not mounted, not 403" rule is enforced.
func (h *Handler) Register(r fiber.Router) {
	if h == nil || h.reg == nil {
		return
	}
	g := r.Group("/_test")
	g.Post("/next-order", h.armNextOrder)
	g.Post("/reset", h.reset)
	g.Get("/state", h.state)
}

type nextOrderReq struct {
	Behaviour string `json:"behaviour"`
	Fraction  string `json:"fraction"`
	Pair      string `json:"pair"`
}

func (h *Handler) armNextOrder(c fiber.Ctx) error {
	var req nextOrderReq
	if err := httpx.BindJSON(c, &req); err != nil {
		return response.BadRequest(c, "ParseError", err.Error())
	}
	m, ok := symbols.FromDash(req.Pair)
	if !ok {
		return response.BadRequest(c, "InvalidSymbol", "pair must be a known market in DASH form, e.g. BTC-USDT")
	}
	d := testctl.Directive{Behaviour: req.Behaviour}
	switch req.Behaviour {
	case testctl.BehaviourReject:
		// no fraction
	case testctl.BehaviourPartial:
		f, err := decimal.NewFromString(req.Fraction)
		if err != nil || !f.IsPositive() || f.GreaterThanOrEqual(decimal.NewFromInt(1)) {
			return response.BadRequest(c, "InvalidFraction",
				"fraction must be a decimal in (0,1) for behaviour=partial")
		}
		d.Fraction = f
	default:
		return response.BadRequest(c, "InvalidBehaviour", `behaviour must be "reject" or "partial"`)
	}
	h.reg.Arm(m.Dash(), d)
	return response.OK(c, fiber.Map{"armed": stateWire(h.reg)})
}

func (h *Handler) reset(c fiber.Ctx) error {
	h.reg.Reset()
	return response.OK(c, fiber.Map{"armed": stateWire(h.reg)})
}

func (h *Handler) state(c fiber.Ctx) error {
	return response.OK(c, fiber.Map{"armed": stateWire(h.reg)})
}

// stateWire renders the registry with the fraction as a string, so a spec can
// read back exactly what it armed.
func stateWire(reg *testctl.Registry) map[string]fiber.Map {
	out := map[string]fiber.Map{}
	for pair, d := range reg.State() {
		e := fiber.Map{"behaviour": d.Behaviour, "pair": d.Pair}
		if d.Behaviour == testctl.BehaviourPartial {
			e["fraction"] = d.Fraction.String()
		}
		out[pair] = e
	}
	return out
}
