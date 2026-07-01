// Package market serves the public (unauthenticated) market-data endpoints,
// byte-shaped to match real Nobitex. All prices are rials EXCEPT OHLCV history
// (Toman). Data is served from the marketdata store, which the NATS feed fills.
package market

import (
	"strconv"
	"strings"

	"nobitex-exchange/internal/domain/symbols"
	"nobitex-exchange/internal/marketdata"

	"github.com/gofiber/fiber/v3"
)

// Handler serves public market data.
type Handler struct {
	store *marketdata.Store
}

// New builds the handler.
func New(store *marketdata.Store) *Handler { return &Handler{store: store} }

// Register mounts the public market routes.
func (h *Handler) Register(r fiber.Router) {
	r.Get("/market/stats", h.stats)
	r.Get("/v3/orderbook/:symbol", h.orderbookV3)
	r.Get("/v2/depth/:symbol", h.depthV2)
	r.Get("/v2/trades/:symbol", h.tradesV2)
	r.Get("/market/udf/config", h.udfConfig)
	r.Get("/market/udf/history", h.udfHistory)
	r.Get("/market/udf/search", h.udfSearch)
	r.Get("/market/udf/symbols", h.udfSymbols)
	r.Get("/v2/options", h.options)
}

// ---- /market/stats ----

type statsEntry struct {
	IsClosed  bool   `json:"isClosed"`
	BestSell  string `json:"bestSell"`
	BestBuy   string `json:"bestBuy"`
	VolumeSrc string `json:"volumeSrc"`
	VolumeDst string `json:"volumeDst"`
	Latest    string `json:"latest"`
	Mark      string `json:"mark"`
	DayLow    string `json:"dayLow"`
	DayHigh   string `json:"dayHigh"`
	DayOpen   string `json:"dayOpen"`
	DayClose  string `json:"dayClose"`
	DayChange string `json:"dayChange"`
}

type statsResp struct {
	Status string                `json:"status"`
	Stats  map[string]statsEntry `json:"stats"`
	Global fiber.Map             `json:"global"`
}

func toEntry(s marketdata.Stats) statsEntry {
	return statsEntry{
		IsClosed: s.IsClosed, BestSell: s.BestSell, BestBuy: s.BestBuy,
		VolumeSrc: s.VolumeSrc, VolumeDst: s.VolumeDst, Latest: s.Latest, Mark: s.Mark,
		DayLow: s.DayLow, DayHigh: s.DayHigh, DayOpen: s.DayOpen, DayClose: s.DayClose,
		DayChange: s.DayChange,
	}
}

func (h *Handler) stats(c fiber.Ctx) error {
	src := c.Query("srcCurrency")
	dst := c.Query("dstCurrency")

	out := map[string]statsEntry{}
	if src == "" && dst == "" {
		for k, s := range h.store.AllStats() {
			if m, ok := symbols.FromDash(k); ok {
				out[m.StatsKey()] = toEntry(s)
			}
		}
	} else {
		if !symbols.IsCurrency(src) {
			return invalidCurrency(c, src)
		}
		if !symbols.IsCurrency(dst) {
			return invalidCurrency(c, dst)
		}
		m, ok := symbols.FromCurrencies(src, dst)
		if !ok {
			return invalidCurrency(c, src+"-"+dst)
		}
		s, has := h.store.GetStats(m.Dash())
		if !has {
			s = marketdata.Stats{} // zeroed entry for a known-but-unseen market
		}
		out[m.StatsKey()] = toEntry(s)
	}
	return c.JSON(statsResp{Status: "ok", Stats: out, Global: fiber.Map{"binance": fiber.Map{}}})
}

func invalidCurrency(c fiber.Ctx, sym string) error {
	return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
		"status":  "failed",
		"code":    "InvalidCurrency",
		"message": "The symbol \"" + sym + "\" is not a valid currency.",
	})
}

// ---- /v3/orderbook/:symbol (+ all) ----

type orderbookResp struct {
	Status         string             `json:"status"`
	LastUpdate     int64              `json:"lastUpdate"`
	LastTradePrice string             `json:"lastTradePrice"`
	Bids           []marketdata.Level `json:"bids"`
	Asks           []marketdata.Level `json:"asks"`
}

type orderbookAllEntry struct {
	LastUpdate     int64              `json:"lastUpdate"`
	LastTradePrice string             `json:"lastTradePrice"`
	Bids           []marketdata.Level `json:"bids"`
	Asks           []marketdata.Level `json:"asks"`
}

func (h *Handler) orderbookV3(c fiber.Ctx) error {
	sym := c.Params("symbol")
	if strings.EqualFold(sym, "all") {
		resp := fiber.Map{"status": "ok"}
		for k, b := range h.store.AllBooks() {
			m, ok := symbols.FromDash(k)
			if !ok {
				continue
			}
			resp[m.Ticker()] = orderbookAllEntry{
				LastUpdate:     b.LastUpdate,
				LastTradePrice: orZero(b.LastTradePrice),
				Bids:           nonNil(b.Bids),
				Asks:           nonNil(b.Asks),
			}
		}
		return c.JSON(resp)
	}
	m, ok := parseSymbol(sym)
	if !ok {
		return invalidSymbol(c, sym)
	}
	b, _ := h.store.GetBook(m.Dash())
	return c.JSON(orderbookResp{
		Status:         "ok",
		LastUpdate:     b.LastUpdate,
		LastTradePrice: orZero(b.LastTradePrice),
		Bids:           nonNil(b.Bids),
		Asks:           nonNil(b.Asks),
	})
}

// ---- /v2/depth/:symbol ----

type depthResp struct {
	Status     string             `json:"status"`
	LastUpdate string             `json:"lastUpdate"`
	Bids       []marketdata.Level `json:"bids"`
	Asks       []marketdata.Level `json:"asks"`
}

func (h *Handler) depthV2(c fiber.Ctx) error {
	m, ok := parseSymbol(c.Params("symbol"))
	if !ok {
		return invalidSymbol(c, c.Params("symbol"))
	}
	b, _ := h.store.GetBook(m.Dash())
	return c.JSON(depthResp{
		Status:     "ok",
		LastUpdate: strconv.FormatInt(b.LastUpdate, 10),
		Bids:       nonNil(b.Bids),
		Asks:       nonNil(b.Asks),
	})
}

// ---- /v2/trades/:symbol ----

type tradeEntry struct {
	Time   int64  `json:"time"`
	Price  string `json:"price"`
	Volume string `json:"volume"`
	Type   string `json:"type"`
}

type tradesResp struct {
	Status string       `json:"status"`
	Trades []tradeEntry `json:"trades"`
}

func (h *Handler) tradesV2(c fiber.Ctx) error {
	m, ok := parseSymbol(c.Params("symbol"))
	if !ok {
		return invalidSymbol(c, c.Params("symbol"))
	}
	trades := h.store.GetTrades(m.Dash(), 100)
	out := make([]tradeEntry, 0, len(trades))
	for _, t := range trades {
		out = append(out, tradeEntry{Time: t.Time, Price: t.Price, Volume: t.Volume, Type: t.Type})
	}
	return c.JSON(tradesResp{Status: "ok", Trades: out})
}

// ---- helpers ----

func parseSymbol(s string) (symbols.Market, bool) {
	if m, ok := symbols.FromTicker(s); ok {
		return m, true
	}
	return symbols.FromDash(s)
}

func invalidSymbol(c fiber.Ctx, sym string) error {
	return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
		"status":  "failed",
		"code":    "InvalidSymbol",
		"message": "The symbol \"" + sym + "\" is not a valid market.",
	})
}

func nonNil(l []marketdata.Level) []marketdata.Level {
	if l == nil {
		return []marketdata.Level{}
	}
	return l
}

func orZero(s string) string {
	if s == "" {
		return "0"
	}
	return s
}
