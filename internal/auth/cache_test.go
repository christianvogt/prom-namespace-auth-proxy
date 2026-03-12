package auth

import (
	"sync"
	"testing"
	"time"
)

func TestCache_SetAndGet(t *testing.T) {
	c := NewCache(time.Minute)
	defer c.Stop()

	key := HashToken("tok-1")
	c.Set(key, []string{"ns-a", "ns-b"})

	got, ok := c.Get(key)
	if !ok {
		t.Fatal("expected cache hit")
	}
	if len(got) != 2 || got[0] != "ns-a" || got[1] != "ns-b" {
		t.Errorf("got %v, want [ns-a ns-b]", got)
	}
}

func TestCache_Miss(t *testing.T) {
	c := NewCache(time.Minute)
	defer c.Stop()

	_, ok := c.Get(HashToken("missing"))
	if ok {
		t.Error("expected cache miss for unknown key")
	}
}

func TestCache_Expiry(t *testing.T) {
	c := NewCache(10 * time.Millisecond)
	defer c.Stop()

	key := HashToken("tok-expire")
	c.Set(key, []string{"ns-a"})

	time.Sleep(30 * time.Millisecond)

	_, ok := c.Get(key)
	if ok {
		t.Error("expected cache miss after TTL expiry")
	}
}

func TestCache_ReturnsCopy(t *testing.T) {
	c := NewCache(time.Minute)
	defer c.Stop()

	key := HashToken("tok-copy")
	c.Set(key, []string{"ns-a", "ns-b"})

	got, _ := c.Get(key)
	got[0] = "mutated"

	got2, _ := c.Get(key)
	if got2[0] != "ns-a" {
		t.Error("Get returned a reference to internal state instead of a copy")
	}
}

func TestCache_SetStoresCopy(t *testing.T) {
	c := NewCache(time.Minute)
	defer c.Stop()

	original := []string{"ns-a"}
	key := HashToken("tok-set-copy")
	c.Set(key, original)

	original[0] = "mutated"

	got, _ := c.Get(key)
	if got[0] != "ns-a" {
		t.Error("Set stored a reference to caller's slice instead of a copy")
	}
}

func TestCache_ConcurrentAccess(t *testing.T) {
	c := NewCache(time.Minute)
	defer c.Stop()

	var wg sync.WaitGroup
	for i := range 100 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			key := HashToken("tok-concurrent")
			c.Set(key, []string{"ns"})
			c.Get(key)
			_ = i
		}(i)
	}
	wg.Wait()
}

func TestCache_EvictExpired(t *testing.T) {
	c := NewCache(10 * time.Millisecond)
	defer c.Stop()

	key := HashToken("tok-sweep")
	c.Set(key, []string{"ns-a"})

	// Wait for the entry to expire, then trigger eviction directly.
	time.Sleep(30 * time.Millisecond)
	c.evictExpired(time.Now())

	c.mu.Lock()
	_, exists := c.entries[key]
	c.mu.Unlock()

	if exists {
		t.Error("expected evictExpired to have removed the expired entry")
	}
}

func TestCache_EvictExpiredKeepsValid(t *testing.T) {
	c := NewCache(time.Minute)
	defer c.Stop()

	key := HashToken("tok-valid")
	c.Set(key, []string{"ns-a"})
	c.evictExpired(time.Now())

	c.mu.Lock()
	_, exists := c.entries[key]
	c.mu.Unlock()

	if !exists {
		t.Error("evictExpired should not remove entries that have not expired")
	}
}

func TestHashToken_Deterministic(t *testing.T) {
	h1 := HashToken("my-token")
	h2 := HashToken("my-token")
	if h1 != h2 {
		t.Errorf("HashToken not deterministic: %q != %q", h1, h2)
	}
	if len(h1) != 64 {
		t.Errorf("expected 64-char hex SHA-256, got %d chars", len(h1))
	}
}

func TestHashToken_DifferentInputs(t *testing.T) {
	if HashToken("a") == HashToken("b") {
		t.Error("different inputs produced the same hash")
	}
}
