package memory

import (
	"context"
	"testing"
	"time"
)

func TestCache(t *testing.T) {
	ctx := context.Background()
	c := New()
	if c.Kind() != "memory" {
		t.Errorf("Kind = %s", c.Kind())
	}
	if err := c.Ping(ctx); err != nil {
		t.Error(err)
	}

	// miss
	if _, ok, _ := c.Get(ctx, "nope"); ok {
		t.Error("miss returned ok")
	}
	// set without ttl, get hit (value is copied)
	_ = c.Set(ctx, "k", []byte("v"), 0)
	v, ok, _ := c.Get(ctx, "k")
	if !ok || string(v) != "v" {
		t.Fatalf("get = %q %v", v, ok)
	}
	v[0] = 'X'
	again, _, _ := c.Get(ctx, "k")
	if string(again) != "v" {
		t.Fatal("cache returned an aliased slice")
	}
	// del
	_ = c.Del(ctx, "k")
	if _, ok, _ := c.Get(ctx, "k"); ok {
		t.Error("key not deleted")
	}
	// ttl expiry
	_ = c.Set(ctx, "t", []byte("x"), 20*time.Millisecond)
	if _, ok, _ := c.Get(ctx, "t"); !ok {
		t.Fatal("ttl key should be present immediately")
	}
	time.Sleep(35 * time.Millisecond)
	if _, ok, _ := c.Get(ctx, "t"); ok {
		t.Fatal("ttl key should have expired")
	}
	if err := c.Close(); err != nil {
		t.Error(err)
	}
}
