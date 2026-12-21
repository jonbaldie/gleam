package proxy

import (
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jonbaldie/gleam/cache"
)

func TestCachedTrailerDeduplicatesRepeatedTrailerNames(t *testing.T) {
	c := cache.NewMemoryCache()
	defer c.Close()

	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Trailer", "X-Dup, x-dup, X-Dup")
		w.Header().Add("Trailer", "X-Dup")
		w.Header().Set("Cache-Control", "max-age=60")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("body"))
		w.Header().Add("X-Dup", "v1")
		w.Header().Add("X-Dup", "v2")
		w.Header().Add(http.TrailerPrefix+"X-Unannounced", "u1")
	})

	h := NewHandler(upstream, c, time.Minute, defaultVaryHeaders)

	missRec := httptest.NewRecorder()
	h.ServeHTTP(missRec, httptest.NewRequest(http.MethodGet, "http://example.com/dup", nil))
	if missRec.Code != http.StatusOK {
		t.Fatalf("miss status = %d, want 200", missRec.Code)
	}

	item, found := c.Get("example.com#/dup")
	if !found {
		t.Fatal("expected cached item after miss")
	}
	wantDup := []string{"v1", "v2"}
	if got := item.Trailer.Values("X-Dup"); !reflect.DeepEqual(got, wantDup) {
		t.Fatalf("cached X-Dup trailers = %v (len %d), want %v", got, len(got), wantDup)
	}
	if got := item.Trailer.Values("X-Unannounced"); !reflect.DeepEqual(got, []string{"u1"}) {
		t.Fatalf("cached X-Unannounced trailers = %v, want [u1]", got)
	}

	hitRec := httptest.NewRecorder()
	h.ServeHTTP(hitRec, httptest.NewRequest(http.MethodGet, "http://example.com/dup", nil))
	if hitRec.Code != http.StatusOK {
		t.Fatalf("hit status = %d, want 200", hitRec.Code)
	}
	if got := hitRec.Result().Trailer.Values("X-Dup"); !reflect.DeepEqual(got, wantDup) {
		t.Fatalf("hit X-Dup trailers = %v (len %d), want %v", got, len(got), wantDup)
	}
}

func TestCachedTrailerRepeatedNamesAvoidAmplification(t *testing.T) {
	c := cache.NewMemoryCache()
	defer c.Close()

	const (
		reps   = 500
		values = 250
	)
	tokens := make([]string, reps)
	for i := range tokens {
		tokens[i] = "X-Dup"
	}
	trailerHeader := strings.Join(tokens, ", ")

	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Trailer", trailerHeader)
		w.Header().Set("Cache-Control", "max-age=60")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
		for i := 0; i < values; i++ {
			w.Header().Add("X-Dup", "v")
		}
	})

	h := NewHandler(upstream, c, time.Minute, defaultVaryHeaders)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://example.com/dup-scale", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	item, found := c.Get("example.com#/dup-scale")
	if !found {
		t.Fatal("expected cached item")
	}
	if got := len(item.Trailer.Values("X-Dup")); got != values {
		t.Fatalf("stored X-Dup values = %d, want %d", got, values)
	}
}

func TestCachedTrailerHTTP11ReplayDoesNotDuplicateValues(t *testing.T) {
	c := cache.NewMemoryCache()
	defer c.Close()

	var originCalls atomic.Int32
	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		originCalls.Add(1)
		w.Header().Add("Trailer", "X-Dup, x-dup, X-Dup")
		w.Header().Add("Trailer", "X-Dup")
		w.Header().Set("Cache-Control", "max-age=60")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("body"))
		w.Header().Add("X-Dup", "v1")
		w.Header().Add("X-Dup", "v2")
	})

	srv := httptest.NewServer(NewHandler(upstream, c, time.Minute, defaultVaryHeaders))
	defer srv.Close()

	want := []string{"v1", "v2"}
	for attempt := 1; attempt <= 2; attempt++ {
		resp, err := srv.Client().Get(srv.URL + "/dup-http11")
		if err != nil {
			t.Fatalf("attempt %d GET failed: %v", attempt, err)
		}
		_, err = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatalf("attempt %d read body failed: %v", attempt, err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("attempt %d status = %d, want 200", attempt, resp.StatusCode)
		}
		if attempt == 2 {
			if got := resp.Trailer.Values("X-Dup"); !reflect.DeepEqual(got, want) {
				t.Fatalf("HTTP/1.1 cache hit X-Dup trailers = %v (len %d), want %v", got, len(got), want)
			}
		}
	}
	if got := originCalls.Load(); got != 1 {
		t.Fatalf("origin calls = %d, want 1", got)
	}
}
