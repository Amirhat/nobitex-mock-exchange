package config

import (
	"strings"
	"testing"
)

func TestLoad_Defaults(t *testing.T) {
	cfg, err := Load("", "does-not-exist") // no file -> defaults + env
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.Host != "127.0.0.1" || cfg.Server.Port != 9110 {
		t.Errorf("server default = %s:%d", cfg.Server.Host, cfg.Server.Port)
	}
	if cfg.Fees.Taker != "0.0025" || cfg.Database.Port != 4000 {
		t.Errorf("defaults wrong: fee=%s dbport=%d", cfg.Fees.Taker, cfg.Database.Port)
	}
	if !cfg.Database.Enabled || !cfg.Cache.Enabled || !cfg.NATS.Enabled || !cfg.WS.Enabled {
		t.Error("infra should default enabled")
	}
	if cfg.Market.FallbackPrice != "50000000000" {
		t.Errorf("fallback price = %s", cfg.Market.FallbackPrice)
	}
}

func TestLoad_EnvOverride(t *testing.T) {
	t.Setenv("NOBITEX_SERVER_PORT", "1234")
	t.Setenv("NOBITEX_FEES_TAKER", "0.001")
	t.Setenv("NOBITEX_DATABASE_HOST", "tidb.example")
	t.Setenv("NOBITEX_SERVER_HOST", "0.0.0.0")
	cfg, err := Load("", "does-not-exist")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.Port != 1234 || cfg.Fees.Taker != "0.001" || cfg.Database.Host != "tidb.example" || cfg.Server.Host != "0.0.0.0" {
		t.Fatalf("env override failed: %+v", cfg.Server)
	}
}

func TestLoad_ValidationErrors(t *testing.T) {
	t.Run("bad-port", func(t *testing.T) {
		t.Setenv("NOBITEX_SERVER_PORT", "70000")
		if _, err := Load("", "does-not-exist"); err == nil {
			t.Fatal("want port validation error")
		}
	})
	t.Run("bad-fee", func(t *testing.T) {
		t.Setenv("NOBITEX_FEES_TAKER", "notanumber")
		if _, err := Load("", "does-not-exist"); err == nil {
			t.Fatal("want fee validation error")
		}
	})
}

func TestDSN(t *testing.T) {
	d := DatabaseConfig{Host: "h", Port: 4000, User: "root", Password: "pw", Name: "db", TLS: true}
	dsn := d.DSN()
	if !strings.Contains(dsn, "root:pw@tcp(h:4000)/db") || !strings.Contains(dsn, "tls=true") ||
		!strings.Contains(dsn, "readTimeout=10s") || !strings.Contains(dsn, "parseTime=true") {
		t.Fatalf("DSN = %s", dsn)
	}
	if !strings.Contains(d.DSNNoDatabase(), "tcp(h:4000)/?") {
		t.Fatalf("DSNNoDatabase = %s", d.DSNNoDatabase())
	}
}

func TestFeeRates(t *testing.T) {
	f := FeesConfig{Maker: "0.001", Taker: "0.005"}
	if f.MakerRate().String() != "0.001" || f.TakerRate().String() != "0.005" {
		t.Fatalf("rates: %s %s", f.MakerRate(), f.TakerRate())
	}
	// malformed / negative -> default 0.0025
	bad := FeesConfig{Maker: "x", Taker: "-1"}
	if bad.MakerRate().String() != "0.0025" || bad.TakerRate().String() != "0.0025" {
		t.Fatalf("bad rates should default: %s %s", bad.MakerRate(), bad.TakerRate())
	}
}

func TestFallbackPriceDecimal(t *testing.T) {
	if (MarketConfig{FallbackPrice: "500"}).FallbackPriceDecimal().String() != "500" {
		t.Error("valid fallback price")
	}
	if !(MarketConfig{FallbackPrice: "-1"}).FallbackPriceDecimal().IsZero() {
		t.Error("negative fallback -> zero")
	}
	if !(MarketConfig{FallbackPrice: "garbage"}).FallbackPriceDecimal().IsZero() {
		t.Error("garbage fallback -> zero")
	}
}

func TestAddrHelpers(t *testing.T) {
	if (ServerConfig{Host: "h", Port: 9110}).Addr() != "h:9110" {
		t.Error("server addr")
	}
	if (WSConfig{Port: 9111}).Addr("0.0.0.0") != "0.0.0.0:9111" {
		t.Error("ws addr")
	}
}
