package symbols

import "testing"

func TestNormalizeCurrency(t *testing.T) {
	cases := map[string]string{
		"BTC":   "btc",
		" Eth ": "eth",
		"IRT":   "rls",
		"irt":   "rls",
		"Toman": "rls",
		"toman": "rls",
		"RLS":   "rls",
		"USDT":  "usdt",
	}
	for in, want := range cases {
		if got := NormalizeCurrency(in); got != want {
			t.Errorf("NormalizeCurrency(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIsCurrency(t *testing.T) {
	// base hit, quote hit, alias, unknown
	for _, c := range []string{"btc", "USDT", "rls", "irt", "toman", "1m_pepe", "100k_floki"} {
		if !IsCurrency(c) {
			t.Errorf("IsCurrency(%q) = false, want true", c)
		}
	}
	for _, c := range []string{"zzz", "", "bitcoin", "us"} {
		if IsCurrency(c) {
			t.Errorf("IsCurrency(%q) = true, want false", c)
		}
	}
}

func TestFromCurrencies_Bounds(t *testing.T) {
	// ok
	if m, ok := FromCurrencies("BTC", "irt"); !ok || m != (Market{"btc", "rls"}) {
		t.Errorf("btc/irt => %+v,%v", m, ok)
	}
	if m, ok := FromCurrencies("eth", "usdt"); !ok || m != (Market{"eth", "usdt"}) {
		t.Errorf("eth/usdt => %+v,%v", m, ok)
	}
	// bad base
	if _, ok := FromCurrencies("zzz", "rls"); ok {
		t.Error("zzz/rls should be invalid (bad base)")
	}
	// valid currency but not a valid QUOTE (rls is a quote, not a base for the quote slot)
	if _, ok := FromCurrencies("btc", "eth"); ok {
		t.Error("btc/eth should be invalid (eth not a quote)")
	}
	// rls as base is invalid even though IsCurrency(rls) is true
	if _, ok := FromCurrencies("rls", "usdt"); ok {
		t.Error("rls/usdt should be invalid (rls not a base)")
	}
}

func TestFromDash_Bounds(t *testing.T) {
	if m, ok := FromDash("BTC-IRT"); !ok || m != (Market{"btc", "rls"}) {
		t.Errorf("BTC-IRT => %+v,%v", m, ok)
	}
	for _, bad := range []string{"BTCIRT", "BTC-IRT-X", "", "BTC", "-", "BTC-"} {
		if _, ok := FromDash(bad); ok {
			t.Errorf("FromDash(%q) should be invalid", bad)
		}
	}
}

func TestFromTicker_AllSuffixesAndBounds(t *testing.T) {
	cases := map[string]Market{
		"BTCIRT":  {"btc", "rls"},
		"BTCUSDT": {"btc", "usdt"},
		"USDTIRT": {"usdt", "rls"}, // USDT base, IRT quote
		"BTCRLS":  {"btc", "rls"},  // explicit RLS suffix
		"TIRT":    {"t", "rls"},    // one-letter base
		"ethusdt": {"eth", "usdt"}, // lowercased input
	}
	for in, want := range cases {
		if m, ok := FromTicker(in); !ok || m != want {
			t.Errorf("FromTicker(%q) = %+v,%v; want %+v", in, m, ok, want)
		}
	}
	// no known suffix, or suffix == whole string (len guard)
	for _, bad := range []string{"BTC", "USDT", "IRT", "RLS", "", "XYZ", "ZZZIRT"} {
		if _, ok := FromTicker(bad); ok {
			t.Errorf("FromTicker(%q) should be invalid", bad)
		}
	}
}

func TestEncodings_BothQuotes(t *testing.T) {
	rial, _ := FromCurrencies("btc", "rls")
	if rial.StatsKey() != "btc-rls" || rial.Ticker() != "BTCIRT" || rial.Dash() != "BTC-IRT" || !rial.IsRial() {
		t.Errorf("rial encodings wrong: %s %s %s", rial.StatsKey(), rial.Ticker(), rial.Dash())
	}
	usdt, _ := FromCurrencies("eth", "usdt")
	if usdt.StatsKey() != "eth-usdt" || usdt.Ticker() != "ETHUSDT" || usdt.Dash() != "ETH-USDT" || usdt.IsRial() {
		t.Errorf("usdt encodings wrong: %s %s %s isRial=%v", usdt.StatsKey(), usdt.Ticker(), usdt.Dash(), usdt.IsRial())
	}
}

func TestToSet(t *testing.T) {
	s := toSet([]string{"a", "b", "a"})
	if len(s) != 2 {
		t.Errorf("toSet dedup failed: %v", s)
	}
	if _, ok := s["a"]; !ok {
		t.Error("toSet missing element")
	}
}
