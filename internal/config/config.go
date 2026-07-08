// Package config loads and validates nobitex-exchange configuration.
//
// Configuration is layered: built-in defaults <- config.yaml <- environment
// variables (prefix NOBITEX_, "_" as the nesting separator). The service boots
// with zero configuration thanks to the defaults registered in setDefaults.
package config

import (
	"fmt"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"github.com/spf13/viper"
)

// Config is the root configuration object.
type Config struct {
	Server   ServerConfig   `mapstructure:"server"`
	Log      LogConfig      `mapstructure:"log"`
	Database DatabaseConfig `mapstructure:"database"`
	Cache    CacheConfig    `mapstructure:"cache"`
	NATS     NATSConfig     `mapstructure:"nats"`
	Fees     FeesConfig     `mapstructure:"fees"`
	Market   MarketConfig   `mapstructure:"market"`
	Auth     AuthConfig     `mapstructure:"auth"`
	WS       WSConfig       `mapstructure:"ws"`
}

// WSConfig configures the Centrifugo-style WebSocket server (separate port,
// same bind host as the HTTP server).
type WSConfig struct {
	Enabled bool `mapstructure:"enabled"`
	Port    int  `mapstructure:"port"`
}

// Addr returns the WebSocket listen address on the given host.
func (w WSConfig) Addr(host string) string { return fmt.Sprintf("%s:%d", host, w.Port) }

type ServerConfig struct {
	Host         string        `mapstructure:"host"`
	Port         int           `mapstructure:"port"`
	ReadTimeout  time.Duration `mapstructure:"read_timeout"`
	WriteTimeout time.Duration `mapstructure:"write_timeout"`
	LogBodies    bool          `mapstructure:"log_bodies"`
}

// Addr returns the host:port listen address.
func (s ServerConfig) Addr() string { return fmt.Sprintf("%s:%d", s.Host, s.Port) }

type LogConfig struct {
	Level  string `mapstructure:"level"`
	Format string `mapstructure:"format"`
}

type DatabaseConfig struct {
	Enabled         bool          `mapstructure:"enabled"`
	Host            string        `mapstructure:"host"`
	Port            int           `mapstructure:"port"`
	User            string        `mapstructure:"user"`
	Password        string        `mapstructure:"password"`
	Name            string        `mapstructure:"name"`
	TLS             bool          `mapstructure:"tls"`
	MaxOpenConns    int           `mapstructure:"max_open_conns"`
	MaxIdleConns    int           `mapstructure:"max_idle_conns"`
	ConnMaxLifetime time.Duration `mapstructure:"conn_max_lifetime"`
}

// dsnParams are shared connection options. The read/write/dial timeouts bound
// every DB round trip so a stalled TiDB connection cannot wedge callers that
// hold the trading mutex.
const dsnParams = "charset=utf8mb4&multiStatements=true&parseTime=true&loc=UTC&timeout=5s&readTimeout=10s&writeTimeout=10s"

// DSN builds a go-sql-driver/mysql DSN matching the house pattern
// (market-data-collector/internal/repos/tidb/helper.go).
func (d DatabaseConfig) DSN() string {
	return fmt.Sprintf("%s:%s@tcp(%s:%d)/%s?tls=%t&%s",
		d.User, d.Password, d.Host, d.Port, d.Name, d.TLS, dsnParams)
}

// DSNNoDatabase is the DSN without a schema selected, used to CREATE DATABASE.
func (d DatabaseConfig) DSNNoDatabase() string {
	return fmt.Sprintf("%s:%s@tcp(%s:%d)/?tls=%t&%s",
		d.User, d.Password, d.Host, d.Port, d.TLS, dsnParams)
}

type CacheConfig struct {
	Enabled  bool   `mapstructure:"enabled"`
	Addr     string `mapstructure:"addr"`
	Password string `mapstructure:"password"`
	DB       int    `mapstructure:"db"`
}

type NATSConfig struct {
	Enabled          bool   `mapstructure:"enabled"`
	URL              string `mapstructure:"url"`
	Username         string `mapstructure:"username"`
	Password         string `mapstructure:"password"`
	OrderbookSubject string `mapstructure:"orderbook_subject"`
	TradeSubject     string `mapstructure:"trade_subject"`
}

type FeesConfig struct {
	Maker string `mapstructure:"maker"`
	Taker string `mapstructure:"taker"`
}

// MakerRate / TakerRate parse the configured fee fractions. They panic-free
// fall back to 0.0025 (0.25%) on a malformed value.
func (f FeesConfig) MakerRate() decimal.Decimal { return parseRate(f.Maker) }
func (f FeesConfig) TakerRate() decimal.Decimal { return parseRate(f.Taker) }

func parseRate(s string) decimal.Decimal {
	d, err := decimal.NewFromString(strings.TrimSpace(s))
	if err != nil || d.IsNegative() {
		return decimal.RequireFromString("0.0025")
	}
	return d
}

type MarketConfig struct {
	FallbackFillDelay time.Duration `mapstructure:"fallback_fill_delay"`
	MatchInterval     time.Duration `mapstructure:"match_interval"`
	// FallbackPrice (rials/quote units) is the placeholder used to fill market
	// orders when there is NO market data at all (no book, no last trade).
	// Setting it to "0" disables fallback fills: such orders are canceled.
	FallbackPrice string `mapstructure:"fallback_price"`
}

// FallbackPriceDecimal parses FallbackPrice; malformed or negative → zero
// (which disables fallback fills).
func (m MarketConfig) FallbackPriceDecimal() decimal.Decimal {
	d, err := decimal.NewFromString(strings.TrimSpace(m.FallbackPrice))
	if err != nil || d.IsNegative() {
		return decimal.Zero
	}
	return d
}

type AuthConfig struct {
	TimestampToleranceSeconds int64 `mapstructure:"timestamp_tolerance_seconds"`
}

// Load reads configuration from the given folder/name (yaml) then overlays env
// vars. A missing config file is not an error — defaults + env are sufficient.
func Load(folder, name string) (*Config, error) {
	v := viper.New()
	setDefaults(v)

	v.SetConfigName(name)
	v.SetConfigType("yaml")
	if folder != "" {
		v.AddConfigPath(folder)
	}
	v.AddConfigPath(".")

	v.SetEnvPrefix("NOBITEX")
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()

	if err := v.ReadInConfig(); err != nil {
		if _, ok := err.(viper.ConfigFileNotFoundError); !ok {
			return nil, fmt.Errorf("read config: %w", err)
		}
	}

	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		return nil, fmt.Errorf("unmarshal config: %w", err)
	}
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func (c *Config) validate() error {
	if c.Server.Port <= 0 || c.Server.Port > 65535 {
		return fmt.Errorf("invalid server.port %d", c.Server.Port)
	}
	if _, err := decimal.NewFromString(c.Fees.Taker); err != nil {
		return fmt.Errorf("invalid fees.taker %q: %w", c.Fees.Taker, err)
	}
	if _, err := decimal.NewFromString(c.Fees.Maker); err != nil {
		return fmt.Errorf("invalid fees.maker %q: %w", c.Fees.Maker, err)
	}
	if c.NATS.Enabled && ((c.NATS.Username == "" && c.NATS.Password != "") || (c.NATS.Username != "" && c.NATS.Password == "")) {
		return fmt.Errorf("nats.username and nats.password must be set together")
	}
	return nil
}

func setDefaults(v *viper.Viper) {
	// 127.0.0.1 by default: /internal/* is unauthenticated, so exposing the
	// mock on all interfaces hands out user creation/topups to the LAN. Docker
	// overrides with NOBITEX_SERVER_HOST=0.0.0.0.
	v.SetDefault("server.host", "127.0.0.1")
	v.SetDefault("server.port", 9110)
	v.SetDefault("server.read_timeout", "15s")
	v.SetDefault("server.write_timeout", "15s")
	v.SetDefault("server.log_bodies", true)

	v.SetDefault("log.level", "info")
	v.SetDefault("log.format", "console")

	v.SetDefault("database.enabled", true)
	v.SetDefault("database.host", "127.0.0.1")
	v.SetDefault("database.port", 4000)
	v.SetDefault("database.user", "root")
	v.SetDefault("database.password", "")
	v.SetDefault("database.name", "nobitex_exchange")
	v.SetDefault("database.tls", false)
	v.SetDefault("database.max_open_conns", 25)
	v.SetDefault("database.max_idle_conns", 5)
	v.SetDefault("database.conn_max_lifetime", "5m")

	v.SetDefault("cache.enabled", true)
	v.SetDefault("cache.addr", "127.0.0.1:6379")
	v.SetDefault("cache.password", "")
	v.SetDefault("cache.db", 0)

	v.SetDefault("nats.enabled", true)
	v.SetDefault("nats.url", "nats://127.0.0.1:4222")
	v.SetDefault("nats.username", "")
	v.SetDefault("nats.password", "")
	v.SetDefault("nats.orderbook_subject", "market.orderbook.nobitex_spot")
	v.SetDefault("nats.trade_subject", "market.trade.nobitex_spot")

	v.SetDefault("fees.maker", "0.0025")
	v.SetDefault("fees.taker", "0.0025")

	v.SetDefault("market.fallback_fill_delay", "200ms")
	v.SetDefault("market.match_interval", "250ms")
	// Placeholder price for fallback fills with zero market data (matches the
	// old stub's hardcoded BTC-IRT-ish placeholder). "0" disables fallback.
	v.SetDefault("market.fallback_price", "50000000000")

	v.SetDefault("auth.timestamp_tolerance_seconds", 0)

	v.SetDefault("ws.enabled", true)
	v.SetDefault("ws.port", 9111)
}
