package monitoring

import (
	"testing"

	"nobitex-exchange/internal/config"
)

func TestNewLogger_FormatsAndLevels(t *testing.T) {
	for _, format := range []string{"json", "console", "other"} {
		for _, level := range []string{"debug", "info", "warn", "error", "unknown"} {
			lg, err := NewLogger(config.LogConfig{Level: level, Format: format})
			if err != nil || lg == nil {
				t.Fatalf("NewLogger(%s,%s) = %v", format, level, err)
			}
			lg.Info("hello") // must not panic
		}
	}
}

func TestNamed(t *testing.T) {
	base, _ := NewLogger(config.LogConfig{Format: "json"})
	child := Named(base, "trading")
	if child == nil {
		t.Fatal("Named returned nil")
	}
	child.Info("tagged")
}
