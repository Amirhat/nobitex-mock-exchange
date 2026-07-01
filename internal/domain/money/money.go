// Package money centralises decimal handling and the single most important
// Nobitex quirk: everywhere EXCEPT OHLCV candles, IRT (Toman) is expressed as
// RLS (Rials) = 10x the Toman value. We keep every monetary value in the
// canonical RIALS form internally and only convert to Toman when rendering
// OHLCV.
package money

import (
	"strings"

	"github.com/shopspring/decimal"
)

// Ten is the Toman<->Rial factor.
var Ten = decimal.NewFromInt(10)

// Zero is a shared zero value.
var Zero = decimal.Zero

// String renders a decimal the way Nobitex does: a plain decimal with trailing
// zeros trimmed (e.g. "0.001457", "103034142910", "0").
func String(d decimal.Decimal) string {
	s := d.String()
	if strings.ContainsRune(s, '.') {
		s = strings.TrimRight(s, "0")
		s = strings.TrimRight(s, ".")
	}
	if s == "" || s == "-" {
		return "0"
	}
	return s
}

// FromString parses a decimal string. An empty string is treated as zero.
func FromString(s string) (decimal.Decimal, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return decimal.Zero, nil
	}
	return decimal.NewFromString(s)
}

// MustFromString parses or returns zero on error (for trusted internal values).
func MustFromString(s string) decimal.Decimal {
	d, err := FromString(s)
	if err != nil {
		return decimal.Zero
	}
	return d
}

// RialsToToman divides a rial value by 10 to obtain Toman — used ONLY for OHLCV
// candle rendering.
func RialsToToman(d decimal.Decimal) decimal.Decimal { return d.Div(Ten) }

// TomanToRials multiplies a Toman value by 10 to obtain Rials.
func TomanToRials(d decimal.Decimal) decimal.Decimal { return d.Mul(Ten) }
