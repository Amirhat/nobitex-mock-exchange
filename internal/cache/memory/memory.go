// Package memory is an in-memory cache.Cache used when Dragonfly is unavailable.
package memory

import (
	"context"
	"sync"
	"time"
)

type entry struct {
	value  []byte
	expire time.Time // zero = no expiry
}

// Cache is a TTL map implementing cache.Cache.
type Cache struct {
	mu sync.RWMutex
	m  map[string]entry
}

// New builds an empty in-memory cache.
func New() *Cache { return &Cache{m: map[string]entry{}} }

func (c *Cache) Kind() string { return "memory" }

func (c *Cache) Get(_ context.Context, key string) ([]byte, bool, error) {
	c.mu.RLock()
	e, ok := c.m[key]
	c.mu.RUnlock()
	if !ok {
		return nil, false, nil
	}
	if !e.expire.IsZero() && time.Now().After(e.expire) {
		c.mu.Lock()
		delete(c.m, key)
		c.mu.Unlock()
		return nil, false, nil
	}
	out := make([]byte, len(e.value))
	copy(out, e.value)
	return out, true, nil
}

func (c *Cache) Set(_ context.Context, key string, value []byte, ttl time.Duration) error {
	e := entry{value: append([]byte(nil), value...)}
	if ttl > 0 {
		e.expire = time.Now().Add(ttl)
	}
	c.mu.Lock()
	c.m[key] = e
	c.mu.Unlock()
	return nil
}

func (c *Cache) Del(_ context.Context, key string) error {
	c.mu.Lock()
	delete(c.m, key)
	c.mu.Unlock()
	return nil
}

func (c *Cache) Ping(context.Context) error { return nil }
func (c *Cache) Close() error               { return nil }
