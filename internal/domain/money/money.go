// Package money centralises decimal handling and the single most important
// Nobitex quirk: everywhere EXCEPT OHLCV candles, IRT (Toman) is expressed as
// RLS (Rials) = 10x the Toman value. We keep every monetary value in the
// canonical RIALS form internally and only convert to Toman when rendering
// OHLCV.
package money

import (
	"errors"
	"strings"

	"github.com/shopspring/decimal"
)

// Ten is the Toman<->Rial factor.
var Ten = decimal.NewFromInt(10)

// Zero is a shared zero value.
var Zero = decimal.Zero

// String renders a decimal the way Nobitex does: a plain decimal with trailing
// zeros trimmed (e.g. "0.001457", "103034142910", "0").
//
// shopspring's String never emits scientific notation and never returns an
// empty or bare-sign string (negative zero normalises to "0"), so only the
// fractional-trim path needs handling.
func String(d decimal.Decimal) string {
	s := d.String()
	if strings.ContainsRune(s, '.') {
		s = strings.TrimRight(s, "0")
		s = strings.TrimRight(s, ".")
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

// MustFromString parses or returns zero on error. Use ONLY for display/feed
// paths where a corrupt value should degrade, never for balance mutations
// (repos must use FromString and fail).
func MustFromString(s string) decimal.Decimal {
	d, err := FromString(s)
	if err != nil {
		return decimal.Zero
	}
	return d
}

// maxWireLen bounds client-supplied decimal strings. 40 chars keeps every
// derived product (price*amount, fee) comfortably inside the VARCHAR(64)
// money columns: 12-digit rial prices x 40-char amounts stay < 64 chars.
const maxWireLen = 40

// ParsePositiveWire parses a client-supplied monetary string with strict
// rules: bounded length, plain decimal notation only (no exponent), and
// strictly positive. This is the single entry point for order/admin amounts.
func ParsePositiveWire(s string) (decimal.Decimal, error) {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > maxWireLen {
		return decimal.Zero, errors.New("invalid decimal length")
	}
	if strings.ContainsAny(s, "eE") {
		return decimal.Zero, errors.New("exponent notation not accepted")
	}
	d, err := decimal.NewFromString(s)
	if err != nil {
		return decimal.Zero, err
	}
	if !d.IsPositive() {
		return decimal.Zero, errors.New("must be positive")
	}
	return d, nil
}

// RialsToToman divides a rial value by 10 to obtain Toman — used ONLY for OHLCV
// candle rendering.
func RialsToToman(d decimal.Decimal) decimal.Decimal { return d.Div(Ten) }

// TomanToRials multiplies a Toman value by 10 to obtain Rials.
func TomanToRials(d decimal.Decimal) decimal.Decimal { return d.Mul(Ten) }
