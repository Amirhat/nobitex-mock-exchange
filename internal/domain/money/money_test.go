package money

import (
	"testing"

	"github.com/shopspring/decimal"
)

func TestString_TrimsTrailingZeros(t *testing.T) {
	cases := map[string]string{
		"0.00145700000000000000": "0.001457",
		"103034142910":           "103034142910",
		"0":                      "0",
		"1.0":                    "1",
		"1.230":                  "1.23",
		"0.000000":               "0",
	}
	for in, want := range cases {
		got := String(decimal.RequireFromString(in))
		if got != want {
			t.Errorf("String(%s) = %q, want %q", in, got, want)
		}
	}
}

func TestRialTomanConversion(t *testing.T) {
	// The core Nobitex precision rule: OHLCV divides rials by 10 to Toman.
	rials := decimal.RequireFromString("1741100") // usdt-rls best buy (rials)
	toman := RialsToToman(rials)
	if String(toman) != "174110" {
		t.Fatalf("RialsToToman(1741100) = %s, want 174110", String(toman))
	}
	if String(TomanToRials(toman)) != "1741100" {
		t.Fatalf("round trip failed")
	}
}

func TestFromString_EmptyIsZero(t *testing.T) {
	d, err := FromString("  ")
	if err != nil || !d.IsZero() {
		t.Fatalf("FromString(empty) = %v, %v", d, err)
	}
}
