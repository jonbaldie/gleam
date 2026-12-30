package cache

import (
	"strings"
	"sync"
	"time"
)

const varyKeySeparator = "#h="

// MemoryCache stores entries in memory and periodically removes expired entries.
// Call Close when the cache is no longer needed to stop its expiry worker.
type MemoryCache struct {
	mu       sync.Mutex
	store    map[string]*memoryEntry
	byPrefix map[string]map[string]struct{}
	stop     chan struct{}
	done     chan struct{}
	stopOnce sync.Once
}

type memoryEntry struct {
	item      *CacheItem
	expiresAt time.Time
}

// NewMemoryCache starts an in-memory cache and its expiry worker.
func NewMemoryCache() *MemoryCache {
	c := &MemoryCache{
		store:    make(map[string]*memoryEntry),
		byPrefix: make(map[string]map[string]struct{}),
		stop:     make(chan struct{}),
		done:     make(chan struct{}),
	}
	ticker := time.NewTicker(time.Minute)
	go c.evictExpired(ticker)
	return c
}

// Set stores a copy of item for the given lifetime, so later mutation of
// the caller's Content slice or Header/Trailer maps cannot change the entry.
func (c *MemoryCache) Set(key string, item CacheItem, ttl time.Duration) {
	stored := cloneCacheItem(item)

	c.mu.Lock()
	defer c.mu.Unlock()

	if _, exists := c.store[key]; !exists {
		c.indexKey(key)
	}
	c.store[key] = &memoryEntry{
		item:      &stored,
		expiresAt: time.Now().Add(ttl),
	}
}

func cloneCacheItem(item CacheItem) CacheItem {
	return CacheItem{
		Content:  append([]byte(nil), item.Content...),
		Header:   CloneHeader(item.Header),
		Trailer:  CloneHeader(item.Trailer),
		Status:   item.Status,
		StoredAt: item.StoredAt,
	}
}

// Get returns a copy of a live item, removing it if it has expired. The
// copy keeps caller mutation of the result from corrupting the stored entry.
func (c *MemoryCache) Get(key string) (*CacheItem, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	entry, found := c.store[key]
	if !found {
		return nil, false
	}
	if !time.Now().Before(entry.expiresAt) {
		c.deleteKey(key)
		return nil, false
	}
	item := cloneCacheItem(*entry.item)
	return &item, true
}

// InvalidatePrefix removes the exact key and its vary variants.
func (c *MemoryCache) InvalidatePrefix(prefix string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	for key := range c.byPrefix[prefix] {
		c.deleteKey(key)
	}
}

func (c *MemoryCache) indexKey(key string) {
	forEachKeyPrefix(key, func(prefix string) {
		keys := c.byPrefix[prefix]
		if keys == nil {
			keys = make(map[string]struct{})
			c.byPrefix[prefix] = keys
		}
		keys[key] = struct{}{}
	})
}

func (c *MemoryCache) deleteKey(key string) {
	delete(c.store, key)
	forEachKeyPrefix(key, func(prefix string) {
		keys := c.byPrefix[prefix]
		delete(keys, key)
		if len(keys) == 0 {
			delete(c.byPrefix, prefix)
		}
	})
}

func forEachKeyPrefix(key string, fn func(string)) {
	fn(key)
	for offset := 0; ; {
		idx := strings.Index(key[offset:], varyKeySeparator)
		if idx < 0 {
			return
		}
		fn(key[:offset+idx])
		offset += idx + len(varyKeySeparator)
	}
}

func (c *MemoryCache) evictExpired(ticker *time.Ticker) {
	defer close(c.done)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			c.mu.Lock()
			now := time.Now()
			for key, entry := range c.store {
				if !now.Before(entry.expiresAt) {
					c.deleteKey(key)
				}
			}
			c.mu.Unlock()
		case <-c.stop:
			return
		}
	}
}

// Close stops the expiry worker and waits for it to finish. Cache operations
// remain available after Close, but expired entries are no longer swept.
func (c *MemoryCache) Close() {
	c.stopOnce.Do(func() { close(c.stop) })
	<-c.done
}
