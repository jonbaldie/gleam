package cache

import (
	"fmt"
	"testing"
	"testing/synctest"
	"time"
)

func TestMemoryCacheInvalidatePrefixMatchesNestedVariantsAndLeavesSiblings(t *testing.T) {
	c := NewMemoryCache()
	defer c.Close()

	c.Set("host#/item", CacheItem{Status: 200}, time.Minute)
	c.Set("host#/item", CacheItem{Status: 201}, time.Minute) // overwrite
	c.Set("host#/item#h=v1", CacheItem{Status: 200}, time.Minute)
	c.Set("host#/item#h=v1#h=nested", CacheItem{Status: 200}, time.Minute)
	c.Set("host#/item2", CacheItem{Status: 200}, time.Minute)
	c.Set("host#/other", CacheItem{Status: 200}, time.Minute)
	c.Set("#h=leading", CacheItem{Status: 200}, time.Minute)

	c.InvalidatePrefix("")
	if _, ok := c.Get("#h=leading"); ok {
		t.Fatal("leading #h= key survived empty-prefix invalidation")
	}
	if _, ok := c.Get("host#/other"); !ok {
		t.Fatal("non-matching key was invalidated by empty prefix")
	}

	c.InvalidatePrefix("host#/item#h=v1")
	if _, ok := c.Get("host#/item#h=v1"); ok {
		t.Fatal("exact variant survived invalidation")
	}
	if _, ok := c.Get("host#/item#h=v1#h=nested"); ok {
		t.Fatal("nested variant survived invalidation")
	}
	if item, ok := c.Get("host#/item"); !ok || item.Status != 201 {
		t.Fatalf("base key after variant invalidation = (%#v, %v), want status 201", item, ok)
	}

	c.InvalidatePrefix("host#/item")
	if _, ok := c.Get("host#/item"); ok {
		t.Fatal("base key survived invalidation")
	}
	if _, ok := c.Get("host#/item2"); !ok {
		t.Fatal("sibling prefix key was invalidated")
	}
	if _, ok := c.Get("host#/other"); !ok {
		t.Fatal("unrelated key was invalidated")
	}
}

func TestMemoryCachePrefixIndexCleanedOnExpiryAndInvalidation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := NewMemoryCache()
		defer c.Close()

		c.Set("host#/get-expire#h=v1", CacheItem{Status: 200}, time.Second)
		c.Set("host#/sweep-expire#h=v1", CacheItem{Status: 200}, 2*time.Second)
		c.Set("host#/invalidated#h=v1", CacheItem{Status: 200}, time.Hour)

		c.InvalidatePrefix("host#/invalidated")
		time.Sleep(time.Second)
		if _, ok := c.Get("host#/get-expire#h=v1"); ok {
			t.Fatal("expired entry returned on Get")
		}
		time.Sleep(time.Minute)
		synctest.Wait()

		c.mu.Lock()
		storeLen := len(c.store)
		indexLen := len(c.byPrefix)
		c.mu.Unlock()
		if storeLen != 0 || indexLen != 0 {
			t.Fatalf("after invalidation and expiry: store=%d byPrefix=%d, want 0 and 0", storeLen, indexLen)
		}
	})
}

func TestMemoryCacheInvalidatePrefixIndependentOfCacheSize(t *testing.T) {
	const (
		entries = 100000
		reps    = 50
	)
	c := NewMemoryCache()
	defer c.Close()

	for i := 0; i < entries; i++ {
		c.Set(fmt.Sprintf("host#/item-%06d#h=abc", i), CacheItem{Status: 200}, time.Hour)
	}

	var elapsed time.Duration
	for i := 0; i < reps; i++ {
		c.Set("host#/target", CacheItem{Status: 200}, time.Hour)
		c.Set("host#/target#h=v1", CacheItem{Status: 200}, time.Hour)
		start := time.Now()
		c.InvalidatePrefix("host#/target")
		c.InvalidatePrefix("host#/missing")
		elapsed += time.Since(start)
	}

	if _, ok := c.Get("host#/target"); ok {
		t.Fatal("target survived invalidation")
	}
	if _, ok := c.Get("host#/target#h=v1"); ok {
		t.Fatal("target variant survived invalidation")
	}
	if elapsed > 25*time.Millisecond {
		t.Fatalf("%d hit+miss InvalidatePrefix pairs on %d entries took %v, want <= 25ms (O(matches), not O(cache size))", reps, entries, elapsed)
	}
}
