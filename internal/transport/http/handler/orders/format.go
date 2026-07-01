package orders

import (
	"strconv"
	"time"

	"nobitex-exchange/internal/domain/entities"
	"nobitex-exchange/internal/domain/money"
	"nobitex-exchange/internal/domain/symbols"

	"github.com/gofiber/fiber/v3"
)

// nobitexTime is the timestamp layout routexec parses
// (2006-01-02T15:04:05.999999-07:00). UTC renders the offset as +00:00.
const nobitexTime = "2006-01-02T15:04:05.999999-07:00"

func fmtTime(t time.Time) string { return t.UTC().Format(nobitexTime) }

// orderJSON renders an order exactly as the Nobitex order object consumed by
// routexec: execution CamelCase, status Active/Done/Canceled, market with a dash,
// price "market" for market orders, decimals as compact strings.
func orderJSON(o *entities.Order) fiber.Map {
	m, _ := symbols.FromCurrencies(o.SrcCurrency, o.DstCurrency)

	price := money.String(o.Price)
	if o.IsMarket() {
		price = "market"
	}

	out := fiber.Map{
		"id":              o.ID,
		"type":            o.Type,
		"execution":       o.Execution,
		"tradeType":       "spot",
		"srcCurrency":     o.SrcCurrency,
		"dstCurrency":     o.DstCurrency,
		"market":          m.Dash(),
		"price":           price,
		"amount":          money.String(o.Amount),
		"matchedAmount":   money.String(o.MatchedAmount),
		"unmatchedAmount": money.String(o.Unmatched()),
		"totalPrice":      money.String(o.TotalPrice),
		"totalOrderPrice": money.String(o.TotalOrderPrice),
		"averagePrice":    money.String(o.AveragePrice),
		"fee":             money.String(o.Fee),
		"status":          o.Status,
		"partial":         o.Partial,
		"user":            strconv.FormatInt(o.UserID, 10),
		"created_at":      fmtTime(o.CreatedAt),
	}
	if o.IsStop() {
		out["param1"] = money.String(o.StopPrice)
	}
	if o.ClientOrderID != "" {
		out["clientOrderId"] = o.ClientOrderID
	}
	return out
}

// tradeJSON renders a user trade like Nobitex's /market/trades/list entries.
func tradeJSON(t *entities.Trade) fiber.Map {
	m, _ := symbols.FromCurrencies(t.SrcCurrency, t.DstCurrency)
	return fiber.Map{
		"id":          t.ID,
		"orderId":     t.OrderID,
		"srcCurrency": t.SrcCurrency,
		"dstCurrency": t.DstCurrency,
		"market":      m.Dash(),
		"type":        t.Type,
		"price":       money.String(t.Price),
		"amount":      money.String(t.Amount),
		"total":       money.String(t.Total),
		"fee":         money.String(t.Fee),
		"feeCurrency": t.FeeCurrency,
		"isMaker":     t.IsMaker,
		"timestamp":   fmtTime(t.CreatedAt),
	}
}
