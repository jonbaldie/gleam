package main

import (
	"strings"
	"testing"
)

func TestLoadConfigRejectsInvalidRedisURL(t *testing.T) {
	t.Setenv("CACHE_TYPE", "redis")
	t.Setenv("REDIS_URL", "not-a-redis-url")

	_, err := loadConfigFromEnv()
	if err == nil || !strings.Contains(err.Error(), "REDIS_URL") {
		t.Fatalf("invalid Redis URL: got %v, want a REDIS_URL configuration error", err)
	}
}

func TestLoadConfigRedisErrorDoesNotExposeCredentials(t *testing.T) {
	t.Setenv("CACHE_TYPE", "redis")
	t.Setenv("REDIS_URL", "redis://user:password@localhost:bad/0?token=secret")

	_, err := loadConfigFromEnv()
	if err == nil {
		t.Fatal("expected invalid Redis URL to fail")
	}
	for _, sensitive := range []string{"password", "token=secret"} {
		if strings.Contains(err.Error(), sensitive) {
			t.Fatalf("Redis URL error exposed %q: %v", sensitive, err)
		}
	}
}
