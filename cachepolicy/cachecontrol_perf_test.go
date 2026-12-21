package cachepolicy

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func largeCacheControlHeader(directives int, trailing string) http.Header {
	parts := make([]string, 0, directives+1)
	for i := 0; i < directives; i++ {
		parts = append(parts, "x-ext=1")
	}
	if trailing != "" {
		parts = append(parts, trailing)
	}
	return http.Header{"Cache-Control": {strings.Join(parts, ", ")}}
}

func TestCacheControlPoliciesAvoidRepeatedSplitting(t *testing.T) {
	resp201 := largeCacheControlHeader(500, "max-age=60")
	reqHdr := largeCacheControlHeader(500, "")
	req := httptest.NewRequest(http.MethodGet, "http://example.com/item", nil)
	req.Header = reqHdr
	now := time.Unix(1700000000, 0)

	if !CanStoreResponse(http.StatusCreated, resp201, nil, false) {
		t.Fatal("expected 201 with max-age=60 to be storable")
	}
	if ttl, ok := FreshnessLifetime(resp201, now, 5*time.Minute); !ok || ttl != time.Minute {
		t.Fatalf("FreshnessLifetime = (%v, %v), want (1m, true)", ttl, ok)
	}
	if ShouldBypass(req) {
		t.Fatal("expected request without no-store/no-cache not to bypass")
	}

	storeAllocs := testing.AllocsPerRun(5, func() {
		_ = CanStoreResponse(http.StatusCreated, resp201, nil, false)
	})
	if storeAllocs > 5 {
		t.Fatalf("CanStoreResponse(201, 500 directives) did %.0f allocs/op, want <= 5", storeAllocs)
	}

	freshAllocs := testing.AllocsPerRun(5, func() {
		_, _ = FreshnessLifetime(resp201, now, 5*time.Minute)
	})
	if freshAllocs > 5 {
		t.Fatalf("FreshnessLifetime(500 directives) did %.0f allocs/op, want <= 5", freshAllocs)
	}

	bypassAllocs := testing.AllocsPerRun(5, func() {
		_ = ShouldBypass(req)
	})
	if bypassAllocs > 5 {
		t.Fatalf("ShouldBypass(500 directives) did %.0f allocs/op, want <= 5", bypassAllocs)
	}
}

func TestCacheControlIgnoresQuotedPublicAndMustRevalidate(t *testing.T) {
	quotedPublic := http.Header{"Cache-Control": {`x-ext="a, public, b"`}}
	if CanStoreResponse(http.StatusCreated, quotedPublic, nil, false) {
		t.Fatal("quoted public inside another directive must not grant explicit 201 cacheability")
	}
	if CanReuse(quotedPublic, true) {
		t.Fatal("quoted public inside another directive must not grant authenticated reuse")
	}
	quotedRevalidate := http.Header{"Cache-Control": {`x-ext="a, must-revalidate, b"`}}
	if CanReuse(quotedRevalidate, true) {
		t.Fatal("quoted must-revalidate inside another directive must not grant authenticated reuse")
	}
}
