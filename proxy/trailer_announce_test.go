package proxy

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jonbaldie/gleam/cache"
)

func TestAnnounceCachedTrailersPreservesExistingCaseInsensitively(t *testing.T) {
	c := cache.NewMemoryCache()
	defer c.Close()

	c.Set("example.com#/tr", cache.CacheItem{
		Content: []byte("body"),
		Header:  http.Header{"Trailer": {"x-alpha, X-Beta"}},
		Trailer: http.Header{
			"X-Alpha": {"a"},
			"X-Beta":  {"b"},
			"X-Gamma": {"g"},
		},
		Status:   http.StatusOK,
		StoredAt: time.Now(),
	}, time.Minute)

	h := NewHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("unexpected upstream call on cache hit")
	}), c, time.Minute, defaultVaryHeaders)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://example.com/tr", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	announced := commaSeparatedHeaderValues(rec.Header().Values("Trailer"))
	counts := make(map[string]int, len(announced))
	for _, tok := range announced {
		counts[http.CanonicalHeaderKey(tok)]++
	}
	for _, want := range []string{"X-Alpha", "X-Beta", "X-Gamma"} {
		if counts[want] != 1 {
			t.Fatalf("Trailer token %q announced %d times (tokens=%v), want 1", want, counts[want], announced)
		}
	}
	if len(counts) != 3 {
		t.Fatalf("unexpected Trailer tokens: %v", announced)
	}
	res := rec.Result()
	if res.Trailer.Get("X-Alpha") != "a" || res.Trailer.Get("X-Beta") != "b" || res.Trailer.Get("X-Gamma") != "g" {
		t.Fatalf("unexpected trailers: %v", res.Trailer)
	}
}

func TestAnnounceCachedTrailersRemovesBlankOnlyDeclaration(t *testing.T) {
	rec := httptest.NewRecorder()
	rec.Header().Set("Trailer", " , , ")
	announceCachedTrailers(rec, &cache.CacheItem{Status: http.StatusOK})
	if got := rec.Header().Values("Trailer"); len(got) != 0 {
		t.Fatalf("blank-only Trailer header not removed: %v", got)
	}
}

func TestAnnounceCachedTrailersScalesLinearly(t *testing.T) {
	const n = 400
	trailer := make(http.Header, n)
	names := make([]string, 0, n)
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("X-Trailer-%04d", i)
		names = append(names, name)
		trailer.Set(name, "v")
	}
	preDeclared := strings.Join(names, ", ")
	item := &cache.CacheItem{
		Content:  []byte("body"),
		Header:   http.Header{"Trailer": {preDeclared}},
		Trailer:  trailer,
		Status:   http.StatusOK,
		StoredAt: time.Now(),
	}

	unannouncedAllocs := testing.AllocsPerRun(5, func() {
		rec := httptest.NewRecorder()
		announceCachedTrailers(rec, item)
	})
	if unannouncedAllocs > 50 {
		t.Fatalf("announceCachedTrailers(unannounced, %d) did %.0f allocs/op, want <= 50", n, unannouncedAllocs)
	}

	preDeclaredAllocs := testing.AllocsPerRun(5, func() {
		rec := httptest.NewRecorder()
		rec.Header()["Trailer"] = []string{preDeclared}
		announceCachedTrailers(rec, item)
	})
	if preDeclaredAllocs > 50 {
		t.Fatalf("announceCachedTrailers(pre-declared, %d) did %.0f allocs/op, want <= 50", n, preDeclaredAllocs)
	}
}
