package market

import (
	"strconv"
	"strings"

	"nobitex-exchange/internal/domain/symbols"

	"github.com/gofiber/fiber/v3"
)

// udfConfigJSON is the exact TradingView UDF datafeed config real Nobitex serves.
const udfConfigJSON = `{"supports_time": true, "supports_search": true, "supports_group_request": false, "supports_marks": false, "supports_timescale_marks": false, "timezone": "Asia/Tehran", "supported_resolutions": ["1", "5", "15", "30", "60", "180", "240", "360", "720", "1D", "2D", "3D"], "exchanges": [{"value": "", "name": "All Exchanges", "desc": ""}, {"value": "Nobitex", "name": "Nobitex", "desc": "Nobitex"}], "symbols_types": [{"name": "All types", "value": ""}, {"name": "Crypto Currency", "value": "crypto-currency"}]}`

func (h *Handler) udfConfig(c fiber.Ctx) error {
	c.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSONCharsetUTF8)
	return c.SendString(udfConfigJSON)
}

// udfHistory returns OHLCV candles. This is the ONLY endpoint whose prices are
// Toman (rials / 10). Empty ranges return {"s":"no_data"} exactly like Nobitex.
func (h *Handler) udfHistory(c fiber.Ctx) error {
	sym := c.Query("symbol")
	m, ok := parseSymbol(sym)
	if !ok {
		return c.JSON(fiber.Map{"s": "error", "errmsg": "invalid symbol"})
	}
	resSec := resolutionSeconds(c.Query("resolution"))
	if resSec == 0 {
		return c.JSON(fiber.Map{"s": "error", "errmsg": "invalid resolution"})
	}
	from, _ := strconv.ParseInt(c.Query("from"), 10, 64)
	to, _ := strconv.ParseInt(c.Query("to"), 10, 64)
	if to == 0 {
		return c.JSON(fiber.Map{"s": "error", "errmsg": "invalid range"})
	}

	candles := h.store.Candles(m.Dash(), resSec, from, to, m.IsRial())
	if len(candles) == 0 {
		return c.JSON(fiber.Map{"s": "no_data"})
	}
	t := make([]int64, len(candles))
	o := make([]float64, len(candles))
	hi := make([]float64, len(candles))
	lo := make([]float64, len(candles))
	cl := make([]float64, len(candles))
	v := make([]float64, len(candles))
	for i, cd := range candles {
		t[i], o[i], hi[i], lo[i], cl[i], v[i] = cd.Time, cd.Open, cd.High, cd.Low, cd.Close, cd.Volume
	}
	return c.JSON(fiber.Map{"s": "ok", "t": t, "o": o, "h": hi, "l": lo, "c": cl, "v": v})
}

type udfSymbolResult struct {
	Symbol      string `json:"symbol"`
	FullName    string `json:"full_name"`
	Description string `json:"description"`
	Exchange    string `json:"exchange"`
	Ticker      string `json:"ticker"`
	Type        string `json:"type"`
}

func (h *Handler) udfSearch(c fiber.Ctx) error {
	query := strings.ToUpper(c.Query("query"))
	limit, _ := strconv.Atoi(c.Query("limit"))
	if limit <= 0 {
		limit = 30
	}
	out := []udfSymbolResult{}
	for k := range h.store.AllStats() {
		m, ok := symbols.FromDash(k)
		if !ok {
			continue
		}
		ticker := m.Ticker()
		if query != "" && !strings.Contains(ticker, query) {
			continue
		}
		out = append(out, udfSymbolResult{
			Symbol: ticker, FullName: "Nobitex:" + ticker, Description: ticker,
			Exchange: "Nobitex", Ticker: ticker, Type: "crypto-currency",
		})
		if len(out) >= limit {
			break
		}
	}
	return c.JSON(out)
}

func (h *Handler) udfSymbols(c fiber.Ctx) error {
	sym := c.Query("symbol")
	m, ok := parseSymbol(sym)
	if !ok {
		return c.JSON(fiber.Map{"s": "error", "errmsg": "unknown_symbol"})
	}
	ticker := m.Ticker()
	return c.JSON(fiber.Map{
		"name":                   ticker,
		"ticker":                 ticker,
		"description":            ticker,
		"type":                   "crypto-currency",
		"exchange":               "Nobitex",
		"listed_exchange":        "Nobitex",
		"timezone":               "Asia/Tehran",
		"session":                "24x7",
		"minmov":                 1,
		"pricescale":             100,
		"has_intraday":           true,
		"has_daily":              true,
		"has_weekly_and_monthly": false,
		"currency_code":          strings.ToUpper(m.Quote),
		"supported_resolutions":  []string{"1", "5", "15", "30", "60", "180", "240", "360", "720", "1D", "2D", "3D"},
	})
}

// options mirrors /v2/options (feature flags). Trimmed to a stable, valid subset.
func (h *Handler) options(c fiber.Ctx) error {
	return c.JSON(fiber.Map{
		"status": "ok",
		"features": fiber.Map{
			"fcmEnabled":   true,
			"walletsToNet": false,
			"autoKYC":      true,
			"enabledFeatures": []string{
				"PriceAlert", "StopLoss", "GiftCard", "OCO", "ShortSell", "Staking",
				"Leverage", "JibitPIP", "LongBuy",
			},
		},
		"nobitex": fiber.Map{
			"allTradesEnabled": true,
			"coizoEnabled":     false,
		},
	})
}

func resolutionSeconds(r string) int64 {
	switch strings.ToUpper(strings.TrimSpace(r)) {
	case "1":
		return 60
	case "5":
		return 300
	case "15":
		return 900
	case "30":
		return 1800
	case "60":
		return 3600
	case "180":
		return 10800
	case "240":
		return 14400
	case "360":
		return 21600
	case "720":
		return 43200
	case "D", "1D":
		return 86400
	case "2D":
		return 172800
	case "3D":
		return 259200
	default:
		if n, err := strconv.Atoi(r); err == nil && n > 0 {
			return int64(n) * 60
		}
		return 0
	}
}
