// Package symbols models Nobitex markets and the several inconsistent symbol
// encodings the real API uses across endpoints:
//
//	stats key       "btc-rls"   (lowercase, dash, Toman quote spelled "rls")
//	orderbook/udf   "BTCIRT"    (uppercase, no dash, Toman quote spelled "IRT")
//	NATS / order    "BTC-IRT"   (uppercase, dash, Toman quote spelled "IRT")
//
// Internally the Toman quote is canonicalised to "rls" (matching what routexec
// sends: srcCurrency/dstCurrency lowercase, irt->rls).
package symbols

import "strings"

// Market is a canonical base/quote pair. Base and Quote are lowercase; Quote is
// one of the entries in quoteCurrencies with Toman canonicalised to "rls".
type Market struct {
	Base  string
	Quote string
}

// quoteCurrencies are the currencies a market can be denominated in.
var quoteCurrencies = map[string]struct{}{
	"rls":  {},
	"usdt": {},
}

// baseCurrencies is the set of tradable base assets. Derived from routexec's
// supportedSymbolsMap; kept generous so the mock accepts anything routexec or
// market-data-collector emit.
var baseCurrencies = toSet([]string{
	"btc", "eth", "ltc", "usdt", "xrp", "bch", "bnb", "eos", "xlm", "etc", "trx",
	"doge", "uni", "dai", "link", "dot", "aave", "ada", "shib", "ftm", "matic",
	"axs", "mana", "sand", "avax", "mkr", "gmt", "usdc", "chz", "grt", "crv",
	"band", "comp", "egld", "hbar", "gal", "wbtc", "imx", "one", "glm", "ens",
	"1m_btt", "sushi", "ldo", "zro", "storj", "ant", "100k_floki", "xmr", "om",
	"rdnt", "t", "atom", "not", "cvx", "xtz", "fil", "uma", "1b_babydoge", "ssv",
	"dao", "blur", "gmx", "w", "skl", "snt", "nmr", "api3", "cvc", "wld", "sol",
	"qnt", "aevo", "fet", "agix", "lpt", "slp", "meme", "bal", "ton", "bat",
	"snx", "trb", "1inch", "rsr", "rndr", "agld", "yfi", "mdt", "lrc", "bico",
	"1m_pepe", "magic", "ethfi", "1m_nft", "arb", "apt", "celr", "algo", "near",
	"zrx", "mask", "egala", "flow", "omg", "ape", "enj", "dydx", "pmn", "woo",
	"jst",
})

// NormalizeCurrency lowercases a currency code and maps Toman aliases to "rls".
func NormalizeCurrency(c string) string { return normalizeCurrency(c) }

// IsCurrency reports whether c (lowercase) is a known currency (base or quote).
func IsCurrency(c string) bool {
	c = normalizeCurrency(c)
	if _, ok := baseCurrencies[c]; ok {
		return true
	}
	_, ok := quoteCurrencies[c]
	return ok
}

// normalizeCurrency lowercases and maps the Toman aliases (irt/toman) to rls.
func normalizeCurrency(c string) string {
	c = strings.ToLower(strings.TrimSpace(c))
	if c == "irt" || c == "toman" {
		return "rls"
	}
	return c
}

// FromCurrencies builds a Market from src/dst currency codes (any case, irt or
// rls accepted for the quote). ok is false if either code is unknown or the
// quote is not a valid quote currency.
func FromCurrencies(src, dst string) (Market, bool) {
	b := normalizeCurrency(src)
	q := normalizeCurrency(dst)
	if _, ok := baseCurrencies[b]; !ok {
		return Market{}, false
	}
	if _, ok := quoteCurrencies[q]; !ok {
		return Market{}, false
	}
	return Market{Base: b, Quote: q}, true
}

// FromDash parses the NATS / order "BTC-IRT" form.
func FromDash(s string) (Market, bool) {
	parts := strings.Split(s, "-")
	if len(parts) != 2 {
		return Market{}, false
	}
	return FromCurrencies(parts[0], parts[1])
}

// FromTicker parses the "BTCIRT" / "BTCUSDT" concatenated form by matching a
// known quote suffix (longest first so USDT wins over the T/IRT ambiguity).
func FromTicker(s string) (Market, bool) {
	up := strings.ToUpper(strings.TrimSpace(s))
	for _, suf := range []string{"USDT", "IRT", "RLS"} {
		if len(up) > len(suf) && strings.HasSuffix(up, suf) {
			base := up[:len(up)-len(suf)]
			return FromCurrencies(base, suf)
		}
	}
	return Market{}, false
}

// StatsKey renders the market as the stats map key: "btc-rls".
func (m Market) StatsKey() string { return m.Base + "-" + m.Quote }

// quoteDisplay spells the quote the way path/ticker/NATS forms do: rls -> IRT.
func (m Market) quoteDisplay() string {
	if m.Quote == "rls" {
		return "IRT"
	}
	return strings.ToUpper(m.Quote)
}

// Ticker renders "BTCIRT" / "BTCUSDT".
func (m Market) Ticker() string {
	return strings.ToUpper(m.Base) + m.quoteDisplay()
}

// Dash renders "BTC-IRT" / "BTC-USDT" (NATS symbol + order.market form).
func (m Market) Dash() string {
	return strings.ToUpper(m.Base) + "-" + m.quoteDisplay()
}

// IsRial reports whether this is a Toman/Rial-quoted market (10x precision rule
// applies to display, and OHLCV divides by 10).
func (m Market) IsRial() bool { return m.Quote == "rls" }

func toSet(xs []string) map[string]struct{} {
	m := make(map[string]struct{}, len(xs))
	for _, x := range xs {
		m[x] = struct{}{}
	}
	return m
}
