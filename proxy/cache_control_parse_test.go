package proxy

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jonbaldie/gleam/cache"
)

func TestWriteHeader1xxThenEmpty200StoresResponse(t *testing.T) {
	c := cache.NewMemoryCache()
	defer c.Close()

	var originCalls atomic.Int32
	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		originCalls.Add(1)
		w.Header().Set("Link", "</style.css>; rel=preload; as=style")
		w.WriteHeader(http.StatusEarlyHints)
		clear(w.Header())
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("final body"))
	})

	srv := httptest.NewServer(NewHandler(upstream, c, time.Minute, defaultVaryHeaders))
	defer srv.Close()

	for attempt := 1; attempt <= 2; attempt++ {
		resp, err := srv.Client().Get(srv.URL + "/hints")
		if err != nil {
			t.Fatalf("attempt %d GET failed: %v", attempt, err)
		}
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatalf("attempt %d read body failed: %v", attempt, err)
		}
		if resp.StatusCode != http.StatusOK || string(body) != "final body" {
			t.Fatalf("attempt %d response = (%d, %q), want (200, %q)", attempt, resp.StatusCode, string(body), "final body")
		}
	}
	if got := originCalls.Load(); got != 1 {
		t.Fatalf("origin calls = %d, want 1 (response after 103 Early Hints must be cached)", got)
	}
}
