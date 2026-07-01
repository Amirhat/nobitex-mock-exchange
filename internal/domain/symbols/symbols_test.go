package symbols

import "testing"

func TestFromCurrencies_IRTAlias(t *testing.T) {
	m, ok := FromCurrencies("BTC", "irt")
	if !ok {
		t.Fatal("BTC/irt should be valid")
	}
	if m.Base != "btc" || m.Quote != "rls" {
		t.Fatalf("got %+v, want btc/rls", m)
	}
}

func TestEncodings(t *testing.T) {
	m, _ := FromCurrencies("btc", "rls")
	if got := m.StatsKey(); got != "btc-rls" {
		t.Errorf("StatsKey = %q, want btc-rls", got)
	}
	if got := m.Ticker(); got != "BTCIRT" {
		t.Errorf("Ticker = %q, want BTCIRT", got)
	}
	if got := m.Dash(); got != "BTC-IRT" {
		t.Errorf("Dash = %q, want BTC-IRT", got)
	}
	if !m.IsRial() {
		t.Error("btc-rls should be a rial market")
	}

	u, _ := FromCurrencies("btc", "usdt")
	if u.Ticker() != "BTCUSDT" || u.Dash() != "BTC-USDT" || u.IsRial() {
		t.Errorf("usdt market encodings wrong: %+v", u)
	}
}

func TestFromTicker_QuoteAmbiguity(t *testing.T) {
	// USDTIRT must parse as base=usdt, quote=rls (IRT), not base=usdti.
	m, ok := FromTicker("USDTIRT")
	if !ok || m.Base != "usdt" || m.Quote != "rls" {
		t.Fatalf("USDTIRT -> %+v ok=%v", m, ok)
	}
	// BTCUSDT -> base btc, quote usdt (USDT suffix wins).
	b, ok := FromTicker("BTCUSDT")
	if !ok || b.Base != "btc" || b.Quote != "usdt" {
		t.Fatalf("BTCUSDT -> %+v ok=%v", b, ok)
	}
}

func TestFromDash(t *testing.T) {
	m, ok := FromDash("ETH-IRT")
	if !ok || m.Base != "eth" || m.Quote != "rls" {
		t.Fatalf("ETH-IRT -> %+v ok=%v", m, ok)
	}
}
