package auth

import (
	"crypto/sha256"
	"fmt"
	"sync"
	"time"
)

// HashToken returns the lowercase hex SHA-256 digest of the raw bearer token.
// Exported so callers in other packages (e.g. handler.go for logging) can use the same algorithm.
func HashToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return fmt.Sprintf("%x", h)
}

// cacheEntry holds a cached namespace list and its expiry time.
type cacheEntry struct {
	namespaces []string
	expiresAt  time.Time
}

// Cache is an in-memory TTL cache for per-user namespace authorization results.
// Keys are SHA-256 hashes of raw bearer tokens to avoid storing the token itself.
// A background goroutine periodically evicts expired entries.
type Cache struct {
	mu      sync.Mutex
	entries map[string]cacheEntry
	ttl     time.Duration
	stop    chan struct{}
}

// NewCache creates a new Cache with the given TTL and starts a background
// goroutine that evicts expired entries every 2×TTL.
func NewCache(ttl time.Duration) *Cache {
	c := &Cache{
		entries: make(map[string]cacheEntry),
		ttl:     ttl,
		stop:    make(chan struct{}),
	}

	sweepInterval := 2 * ttl
	if sweepInterval < time.Second {
		sweepInterval = time.Second
	}
	go c.sweepLoop(sweepInterval)

	return c
}

// Stop terminates the background eviction goroutine.
func (c *Cache) Stop() {
	close(c.stop)
}

func (c *Cache) sweepLoop(interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-c.stop:
			return
		case now := <-ticker.C:
			c.evictExpired(now)
		}
	}
}

func (c *Cache) evictExpired(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for key, entry := range c.entries {
		if now.After(entry.expiresAt) {
			delete(c.entries, key)
		}
	}
}

// Get retrieves a cached namespace list for the given hashed token key.
// Returns (namespaces, true) on a valid cache hit, (nil, false) on a miss or expired entry.
func (c *Cache) Get(key string) ([]string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok || time.Now().After(entry.expiresAt) {
		delete(c.entries, key)
		return nil, false
	}
	result := make([]string, len(entry.namespaces))
	copy(result, entry.namespaces)
	return result, true
}

// Set stores a namespace list in the cache under the given hashed token key.
func (c *Cache) Set(key string, namespaces []string) {
	stored := make([]string, len(namespaces))
	copy(stored, namespaces)

	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries[key] = cacheEntry{
		namespaces: stored,
		expiresAt:  time.Now().Add(c.ttl),
	}
}
