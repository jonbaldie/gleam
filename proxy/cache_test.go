package proxy

import (
	"testing"

	"github.com/jonbaldie/gleam/cache"
)

func newTestCache(t *testing.T) *cache.MemoryCache {
	t.Helper()
	c := cache.NewMemoryCache()
	t.Cleanup(c.Close)
	return c
}

// metadataTestCache exposes MemoryCache through the MetadataCache interface so
// handler tests can exercise the metadata reuse path without Redis.
type metadataTestCache struct {
	*cache.MemoryCache
}

func (c metadataTestCache) GetMetadata(key string) (*cache.CacheItem, bool) {
	return c.Get(key)
}
