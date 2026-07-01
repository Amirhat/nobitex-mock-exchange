// Package cache defines the key/value cache port (DragonflyDB in production, an
// in-memory map as fallback) used for hot market data such as latest orderbook
// snapshots.
package cache

import (
	"context"
	"time"
)

// Cache is a minimal byte-oriented key/value store with TTLs.
type Cache interface {
	Get(ctx context.Context, key string) ([]byte, bool, error)
	Set(ctx context.Context, key string, value []byte, ttl time.Duration) error
	Del(ctx context.Context, key string) error
	Ping(ctx context.Context) error
	Close() error
	// Kind reports "dragonfly" or "memory".
	Kind() string
}
