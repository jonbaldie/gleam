package cache

import (
	"bytes"
	"log"
	"strings"
	"testing"
	"time"
)

func TestNewRedisCacheParsesURL(t *testing.T) {
	tests := []struct {
		url, addr, username, password string
		db                            int
	}{
		{"redis://myuser:mypassword@myhost:1234/5", "myhost:1234", "myuser", "mypassword", 5},
		{"redis://localhost:6379/0", "localhost:6379", "", "", 0},
	}
	for _, tt := range tests {
		t.Run(tt.url, func(t *testing.T) {
			c, err := NewRedisCache(tt.url)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = c.Close() })
			opts := c.client.Options()
			if opts.Addr != tt.addr || opts.Username != tt.username || opts.Password != tt.password || opts.DB != tt.db {
				t.Fatalf("Redis options = %#v", opts)
			}
		})
	}
}

func TestNewRedisCacheRejectsInvalidURL(t *testing.T) {
	const raw = "redis://user:password@localhost:bad/0?token=secret"
	c, err := NewRedisCache(raw)
	if err == nil || c != nil {
		t.Fatalf("invalid Redis URL: cache = %v, error = %v", c, err)
	}
	for _, sensitive := range []string{"password", "token=secret"} {
		if strings.Contains(err.Error(), sensitive) {
			t.Fatalf("constructor error exposed %q: %v", sensitive, err)
		}
	}
}

func TestRedisSetLogsCacheKeyFingerprintNotRequestURI(t *testing.T) {
	var logs bytes.Buffer
	previousOutput := log.Writer()
	previousFlags := log.Flags()
	log.SetOutput(&logs)
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(previousOutput)
		log.SetFlags(previousFlags)
	})

	cache, err := NewRedisCache("redis://127.0.0.1:6379/0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cache.Close() })

	const key = "example.com#/callback?access_token=secret-value"
	cache.Set(key, CacheItem{Status: 99}, time.Minute)

	output := logs.String()
	if strings.Contains(output, key) || strings.Contains(output, "secret-value") {
		t.Fatalf("Redis error log exposed request key: %q", output)
	}
	if !strings.Contains(output, "key-id=") {
		t.Fatalf("Redis error log lacks a cache-key fingerprint: %q", output)
	}
}
