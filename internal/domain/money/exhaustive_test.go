package money

import (
	"strings"
	"testing"

	"github.com/shopspring/decimal"
)

func d(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func TestString_AllForms(t *testing.T) {
	cases := []struct{ in, want string }{
		{"0", "0"},
		{"0.0", "0"},
		{"0.000000", "0"},
		{"1", "1"},
		{"1.0", "1"},
		{"1.230", "1.23"},
		{"103034142910", "103034142910"},          // integer, no dot -> untouched
		{"0.00145700000000000000", "0.001457"},     // fractional trim
		{"-1.5", "-1.5"},                           // negative fractional
		{"-1.500", "-1.5"},                         // negative trim
		{"-100", "-100"},                           // negative integer
		{"0.10", "0.1"},
		{"1000.00010", "1000.0001"},
	}
	for _, c := range cases {
		if got := String(d(c.in)); got != c.want {
			t.Errorf("String(%s) = %q, want %q", c.in, got, c.want)
		}
	}
}

// String must never emit exponent notation and must round-trip through itself.
func TestString_NoExponentIdempotent(t *testing.T) {
	for _, in := range []string{"0.000000000000000001", "123456789012345678", "-0.0000005"} {
		got := String(d(in))
		if strings.ContainsAny(got, "eE") {
			t.Fatalf("String(%s)=%q contains exponent", in, got)
		}
		if again := String(d(got)); again != got {
			t.Fatalf("String not idempotent: %q -> %q", got, again)
		}
	}
}

func TestFromString(t *testing.T) {
	// empty / whitespace -> zero, no error
	for _, in := range []string{"", "   ", "\t"} {
		v, err := FromString(in)
		if err != nil || !v.IsZero() {
			t.Errorf("FromString(%q) = %v, %v; want 0,nil", in, v, err)
		}
	}
	// valid
	v, err := FromString("  103300000000 ")
	if err != nil || v.String() != "103300000000" {
		t.Errorf("FromString valid = %v, %v", v, err)
	}
	// invalid
	if _, err := FromString("abc"); err == nil {
		t.Error("FromString(abc) should error")
	}
}

func TestMustFromString(t *testing.T) {
	if got := MustFromString("1.5"); !got.Equal(d("1.5")) {
		t.Errorf("MustFromString(1.5) = %s", got)
	}
	if got := MustFromString("garbage"); !got.IsZero() {
		t.Errorf("MustFromString(garbage) = %s, want 0", got)
	}
	if got := MustFromString(""); !got.IsZero() {
		t.Errorf("MustFromString(empty) = %s, want 0", got)
	}
}

func TestParsePositiveWire(t *testing.T) {
	// valid
	v, err := ParsePositiveWire("0.001")
	if err != nil || !v.Equal(d("0.001")) {
		t.Fatalf("valid = %v, %v", v, err)
	}
	// trims whitespace
	if v, err := ParsePositiveWire("  5 "); err != nil || !v.Equal(d("5")) {
		t.Fatalf("trim = %v, %v", v, err)
	}

	bad := map[string]string{
		"empty":          "",
		"whitespaceonly": "   ",
		"too-long":       strings.Repeat("9", 41),
		"exp-lower":      "1e3",
		"exp-upper":      "1E3",
		"not-a-number":   "abc",
		"zero":           "0",
		"negative":       "-1",
		"negative-frac":  "-0.5",
	}
	for name, in := range bad {
		if _, err := ParsePositiveWire(in); err == nil {
			t.Errorf("ParsePositiveWire(%s=%q) should error", name, in)
		}
	}
	// exactly maxWireLen is allowed; one over is not.
	ok := "1." + strings.Repeat("0", maxWireLen-2) // len == maxWireLen, ends "1.000..."
	if len(ok) != maxWireLen {
		t.Fatalf("test setup: len=%d", len(ok))
	}
	if _, err := ParsePositiveWire(ok); err != nil {
		t.Errorf("len==max should pass: %v", err)
	}
}

func TestRialTomanRoundTrip(t *testing.T) {
	rials := d("1741100")
	if got := RialsToToman(rials); !got.Equal(d("174110")) {
		t.Errorf("RialsToToman = %s, want 174110", got)
	}
	if got := TomanToRials(d("174110")); !got.Equal(rials) {
		t.Errorf("TomanToRials = %s, want 1741100", got)
	}
	// odd rial value keeps the fractional Toman
	if got := String(RialsToToman(d("15"))); got != "1.5" {
		t.Errorf("RialsToToman(15) = %s, want 1.5", got)
	}
}

func TestSharedVars(t *testing.T) {
	if !Ten.Equal(decimal.NewFromInt(10)) {
		t.Error("Ten != 10")
	}
	if !Zero.IsZero() {
		t.Error("Zero not zero")
	}
}
