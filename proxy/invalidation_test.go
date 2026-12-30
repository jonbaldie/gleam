package proxy

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestProxySuccessfulPOSTInvalidatesCachedGET reproduces issue #58: a
// successful POST to a URI must invalidate stored GET responses for that URI
// (RFC 9111 section 4.4), so a subsequent GET reaches the origin instead of
// serving data from before the write.
func TestProxySuccessfulPOSTInvalidatesCachedGET(t *testing.T) {
	var getCalls atomic.Int32
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			if getCalls.Add(1) == 1 {
				_, _ = w.Write([]byte("old"))
				return
			}
			_, _ = w.Write([]byte("new"))
		case http.MethodPost:
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected origin request %s %s", r.Method, r.URL)
		}
	})

	c := newTestCache(t)
	handler := mustCachingProxyHandler(t, origin, c, time.Minute)

	first := httptest.NewRequest(http.MethodGet, "/resource", nil)
	firstResp := httptest.NewRecorder()
	handler.ServeHTTP(firstResp, first)
	if body := firstResp.Body.String(); body != "old" {
		t.Fatalf("expected first GET body %q, got %q", "old", body)
	}

	post := httptest.NewRequest(http.MethodPost, "/resource", nil)
	postResp := httptest.NewRecorder()
	handler.ServeHTTP(postResp, post)
	if postResp.Code != http.StatusNoContent {
		t.Fatalf("expected POST status %d, got %d", http.StatusNoContent, postResp.Code)
	}

	second := httptest.NewRequest(http.MethodGet, "/resource", nil)
	secondResp := httptest.NewRecorder()
	handler.ServeHTTP(secondResp, second)
	if body := secondResp.Body.String(); body != "new" {
		t.Fatalf("expected final GET to fetch %q from origin after successful POST, got stale %q", "new", body)
	}
	if got := getCalls.Load(); got != 2 {
		t.Fatalf("expected two origin GET calls after invalidation, got %d", got)
	}
}

// Invalidation must follow the status actually sent: net/http is
// first-send-wins, so superfluous later WriteHeader calls (or a WriteHeader
// after an implicit-200 Flush/Write) must not flip the decision.
func TestProxyInvalidationFollowsSentStatus(t *testing.T) {
	tests := []struct {
		name        string
		post        func(w http.ResponseWriter)
		wantWire    int
		invalidates bool
	}{
		{
			name: "created then superfluous 500",
			post: func(w http.ResponseWriter) {
				w.WriteHeader(http.StatusCreated)
				w.WriteHeader(http.StatusInternalServerError)
			},
			wantWire:    http.StatusCreated,
			invalidates: true,
		},
		{
			name: "flush then 500",
			post: func(w http.ResponseWriter) {
				w.(http.Flusher).Flush()
				w.WriteHeader(http.StatusInternalServerError)
			},
			wantWire:    http.StatusOK,
			invalidates: true,
		},
		{
			name: "implicit write then 500",
			post: func(w http.ResponseWriter) {
				_, _ = w.Write([]byte("posted"))
				w.WriteHeader(http.StatusInternalServerError)
			},
			wantWire:    http.StatusOK,
			invalidates: true,
		},
		{
			name: "error then superfluous 201",
			post: func(w http.ResponseWriter) {
				w.WriteHeader(http.StatusInternalServerError)
				w.WriteHeader(http.StatusCreated)
			},
			wantWire:    http.StatusInternalServerError,
			invalidates: false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var getCalls atomic.Int32
			origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method {
				case http.MethodGet:
					if getCalls.Add(1) == 1 {
						_, _ = w.Write([]byte("old"))
						return
					}
					_, _ = w.Write([]byte("new"))
				case http.MethodPost:
					tc.post(w)
				}
			})

			c := newTestCache(t)
			handler := mustCachingProxyHandler(t, origin, c, time.Minute)
			handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/resource", nil))

			postResp := httptest.NewRecorder()
			handler.ServeHTTP(postResp, httptest.NewRequest(http.MethodPost, "/resource", nil))
			if postResp.Code != tc.wantWire {
				t.Fatalf("wire POST status = %d, want %d", postResp.Code, tc.wantWire)
			}

			wantBody, wantCalls := "old", int32(1)
			if tc.invalidates {
				wantBody, wantCalls = "new", 2
			}
			finalResp := httptest.NewRecorder()
			handler.ServeHTTP(finalResp, httptest.NewRequest(http.MethodGet, "/resource", nil))
			if body := finalResp.Body.String(); body != wantBody {
				t.Fatalf("final GET body = %q, want %q (invalidates=%v)", body, wantBody, tc.invalidates)
			}
			if got := getCalls.Load(); got != wantCalls {
				t.Fatalf("origin GET calls = %d, want %d", got, wantCalls)
			}
		})
	}
}

// An absolute-form unsafe request has the same effective request URI as its
// origin-form equivalent, so it must invalidate the cached representation.
func TestProxyAbsoluteFormPOSTInvalidatesCachedGET(t *testing.T) {
	var getCalls atomic.Int32
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			if getCalls.Add(1) == 1 {
				_, _ = w.Write([]byte("old"))
				return
			}
			_, _ = w.Write([]byte("new"))
		case http.MethodPost:
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected origin request %s %s", r.Method, r.URL)
		}
	})

	c := newTestCache(t)
	handler := mustCachingProxyHandler(t, origin, c, time.Minute)

	first := httptest.NewRequest(http.MethodGet, "/resource", nil)
	firstResp := httptest.NewRecorder()
	handler.ServeHTTP(firstResp, first)
	if body := firstResp.Body.String(); body != "old" {
		t.Fatalf("expected first GET body %q, got %q", "old", body)
	}

	post := httptest.NewRequest(http.MethodPost, "http://example.com/resource", nil)
	postResp := httptest.NewRecorder()
	handler.ServeHTTP(postResp, post)
	if postResp.Code != http.StatusNoContent {
		t.Fatalf("expected POST status %d, got %d", http.StatusNoContent, postResp.Code)
	}

	second := httptest.NewRequest(http.MethodGet, "/resource", nil)
	secondResp := httptest.NewRecorder()
	handler.ServeHTTP(secondResp, second)
	if body := secondResp.Body.String(); body != "new" {
		t.Fatalf("expected final GET to fetch %q after absolute-form POST, got stale %q", "new", body)
	}
	if got := getCalls.Load(); got != 2 {
		t.Fatalf("expected two origin GET calls after invalidation, got %d", got)
	}
}

// A cache key is the host+URI base plus an optional hash suffix encoding the
// configured vary headers the request carried, so invalidation must remove
// every variant for the URI, not just the incoming request's own key.
func TestProxySuccessfulPOSTInvalidatesAllVaryVariants(t *testing.T) {
	var getCalls atomic.Int32
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		getCalls.Add(1)
		// Authenticated requests only reuse responses that permit shared
		// caching explicitly (RFC 9111 section 3.5).
		w.Header().Set("Cache-Control", "public")
		_, _ = w.Write([]byte("state-" + r.Header.Get("Authorization")))
	})

	c := newTestCache(t)
	handler := mustCachingProxyHandler(t, origin, c, time.Minute)

	for _, authorization := range []string{"Bearer alpha", "Bearer beta"} {
		req := httptest.NewRequest(http.MethodGet, "/resource", nil)
		req.Header.Set("Authorization", authorization)
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, req)
		if _, found := c.Get(cacheKeyForRequest(req)); !found {
			t.Fatalf("expected %q response to be cached", authorization)
		}
	}

	post := httptest.NewRequest(http.MethodPost, "/resource", nil)
	postResp := httptest.NewRecorder()
	handler.ServeHTTP(postResp, post)
	if postResp.Code != http.StatusNoContent {
		t.Fatalf("expected POST status %d, got %d", http.StatusNoContent, postResp.Code)
	}

	req := httptest.NewRequest(http.MethodGet, "/resource", nil)
	req.Header.Set("Authorization", "Bearer alpha")
	resp := httptest.NewRecorder()
	handler.ServeHTTP(resp, req)
	if body := resp.Body.String(); body != "state-Bearer alpha" {
		t.Fatalf("expected origin refetch after invalidating all variants, got %q", body)
	}
	if got := getCalls.Load(); got != 3 {
		t.Fatalf("expected three origin GET calls (two cached, one refetch), got %d", got)
	}
}

// Non-error responses are 2xx or 3xx (RFC 9111 section 4.4); 4xx and 5xx
// responses leave stored responses for the target URI intact.
func TestProxyFailedPOSTKeepsCachedGET(t *testing.T) {
	for _, status := range []int{http.StatusBadRequest, http.StatusInternalServerError, http.StatusBadGateway} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var getCalls atomic.Int32
			origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method {
				case http.MethodGet:
					getCalls.Add(1)
					_, _ = w.Write([]byte("old"))
				case http.MethodPost:
					w.WriteHeader(status)
				default:
					t.Errorf("unexpected origin request %s %s", r.Method, r.URL)
				}
			})

			c := newTestCache(t)
			handler := mustCachingProxyHandler(t, origin, c, time.Minute)

			get := httptest.NewRequest(http.MethodGet, "/resource", nil)
			first := httptest.NewRecorder()
			handler.ServeHTTP(first, get)

			post := httptest.NewRequest(http.MethodPost, "/resource", nil)
			postResp := httptest.NewRecorder()
			handler.ServeHTTP(postResp, post)
			if postResp.Code != status {
				t.Fatalf("expected POST status %d, got %d", status, postResp.Code)
			}
			if _, found := c.Get(cacheKeyForRequest(get)); !found {
				t.Fatalf("status %d must not invalidate the cached entry", status)
			}

			second := httptest.NewRecorder()
			handler.ServeHTTP(second, get)
			if body := second.Body.String(); body != "old" {
				t.Fatalf("expected cached body %q after failed POST, got %q", "old", body)
			}
			if got := getCalls.Load(); got != 1 {
				t.Fatalf("expected one origin GET call (second GET served from cache), got %d", got)
			}
		})
	}
}

func TestProxyRedirectPOSTInvalidatesCachedGET(t *testing.T) {
	var getCalls atomic.Int32
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			http.Redirect(w, r, "/elsewhere", http.StatusSeeOther)
			return
		}
		if getCalls.Add(1) == 1 {
			_, _ = w.Write([]byte("old"))
			return
		}
		_, _ = w.Write([]byte("new"))
	})

	c := newTestCache(t)
	handler := mustCachingProxyHandler(t, origin, c, time.Minute)

	first := httptest.NewRecorder()
	handler.ServeHTTP(first, httptest.NewRequest(http.MethodGet, "/resource", nil))
	if body := first.Body.String(); body != "old" {
		t.Fatalf("expected first GET body %q, got %q", "old", body)
	}

	postResp := httptest.NewRecorder()
	handler.ServeHTTP(postResp, httptest.NewRequest(http.MethodPost, "/resource", nil))
	if postResp.Code != http.StatusSeeOther {
		t.Fatalf("expected POST status %d, got %d", http.StatusSeeOther, postResp.Code)
	}

	second := httptest.NewRecorder()
	handler.ServeHTTP(second, httptest.NewRequest(http.MethodGet, "/resource", nil))
	if body := second.Body.String(); body != "new" {
		t.Fatalf("expected 3xx POST response to invalidate cached GET, got stale %q", body)
	}
}

func TestProxySuccessfulUnsafeMethodsInvalidateCachedGET(t *testing.T) {
	for _, method := range []string{http.MethodPut, http.MethodPatch, http.MethodDelete} {
		t.Run(method, func(t *testing.T) {
			var getCalls atomic.Int32
			origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					if getCalls.Add(1) == 1 {
						_, _ = w.Write([]byte("old"))
						return
					}
					_, _ = w.Write([]byte("new"))
					return
				}
				w.WriteHeader(http.StatusNoContent)
			})

			c := newTestCache(t)
			handler := mustCachingProxyHandler(t, origin, c, time.Minute)

			get := httptest.NewRequest(http.MethodGet, "/resource", nil)
			first := httptest.NewRecorder()
			handler.ServeHTTP(first, get)
			if body := first.Body.String(); body != "old" {
				t.Fatalf("expected first GET body %q, got %q", "old", body)
			}

			resp := httptest.NewRecorder()
			handler.ServeHTTP(resp, httptest.NewRequest(method, "/resource", nil))
			if resp.Code != http.StatusNoContent {
				t.Fatalf("expected %s status %d, got %d", method, http.StatusNoContent, resp.Code)
			}

			second := httptest.NewRecorder()
			handler.ServeHTTP(second, get)
			if body := second.Body.String(); body != "new" {
				t.Fatalf("expected successful %s to invalidate cached GET, got stale %q", method, body)
			}
		})
	}
}

// Safe methods do not change origin state, so a 2xx to GET/HEAD/OPTIONS/TRACE
// must leave stored responses for the URI intact (RFC 9111 section 4.4).
func TestProxySafeMethodsDoNotInvalidateCachedGET(t *testing.T) {
	var getCalls atomic.Int32
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			getCalls.Add(1)
			_, _ = w.Write([]byte("old"))
			return
		}
		w.WriteHeader(http.StatusOK)
	})

	c := newTestCache(t)
	handler := mustCachingProxyHandler(t, origin, c, time.Minute)

	get := httptest.NewRequest(http.MethodGet, "/resource", nil)
	first := httptest.NewRecorder()
	handler.ServeHTTP(first, get)

	for _, method := range []string{http.MethodHead, http.MethodOptions, http.MethodTrace} {
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, httptest.NewRequest(method, "/resource", nil))
		if resp.Code != http.StatusOK {
			t.Fatalf("expected %s status %d, got %d", method, http.StatusOK, resp.Code)
		}
	}

	second := httptest.NewRecorder()
	handler.ServeHTTP(second, get)
	if body := second.Body.String(); body != "old" {
		t.Fatalf("expected safe 2xx responses to keep cached body %q, got %q", "old", body)
	}
	if got := getCalls.Load(); got != 1 {
		t.Fatalf("expected safe methods not to invalidate, got %d origin GET calls", got)
	}
}

// Percent-encoded unreserved characters name the same resource as their
// plain form (RFC 9110 section 4.2.3), so a successful POST to /%72es must
// invalidate the entry stored by GET /res, and GET /%72es must serve the
// entry stored by GET /res.
func TestProxyEncodedPathFormsShareEntryAndInvalidation(t *testing.T) {
	var getCalls atomic.Int32
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			if getCalls.Add(1) == 1 {
				_, _ = w.Write([]byte("old"))
				return
			}
			_, _ = w.Write([]byte("new"))
		case http.MethodPost:
			w.WriteHeader(http.StatusNoContent)
		}
	})

	c := newTestCache(t)
	handler := mustCachingProxyHandler(t, origin, c, time.Minute)

	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/res", nil))

	encoded := httptest.NewRecorder()
	handler.ServeHTTP(encoded, httptest.NewRequest(http.MethodGet, "/%72es", nil))
	if body := encoded.Body.String(); body != "old" {
		t.Fatalf("encoded GET body = %q, want cached %q", body, "old")
	}
	if got := getCalls.Load(); got != 1 {
		t.Fatalf("origin GET calls = %d, want 1 (encoded form must share the plain entry)", got)
	}

	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/%72es", nil))

	final := httptest.NewRecorder()
	handler.ServeHTTP(final, httptest.NewRequest(http.MethodGet, "/res", nil))
	if body := final.Body.String(); body != "new" {
		t.Fatalf("final GET body = %q, want %q after encoded POST invalidation", body, "new")
	}
	if got := getCalls.Load(); got != 2 {
		t.Fatalf("origin GET calls = %d, want 2", got)
	}
}

// Dot-segment forms name the same resource as their cleaned form in the
// library handler (no mux clean-path redirect), so POST /a/../b must
// invalidate GET /b.
func TestProxyDotSegmentPOSTInvalidatesPlainGET(t *testing.T) {
	var getCalls atomic.Int32
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			if getCalls.Add(1) == 1 {
				_, _ = w.Write([]byte("old"))
				return
			}
			_, _ = w.Write([]byte("new"))
		case http.MethodPost:
			w.WriteHeader(http.StatusNoContent)
		}
	})

	c := newTestCache(t)
	handler := mustCachingProxyHandler(t, origin, c, time.Minute)

	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/b", nil))
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/a/../b", nil))

	final := httptest.NewRecorder()
	handler.ServeHTTP(final, httptest.NewRequest(http.MethodGet, "/b", nil))
	if body := final.Body.String(); body != "new" {
		t.Fatalf("final GET body = %q, want %q after dot-segment POST invalidation", body, "new")
	}
	if got := getCalls.Load(); got != 2 {
		t.Fatalf("origin GET calls = %d, want 2", got)
	}
}

// The invalidation wrapper must not introduce buffering on the non-GET path:
// the origin's first POST response chunk must reach the client before the
// origin has finished writing the response.
func TestProxyPOSTStreamsResponseWithoutBuffering(t *testing.T) {
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("first\n"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		_, _ = w.Write([]byte("second"))
	})

	handler := mustCachingProxyHandler(t, origin, newTestCache(t), time.Minute)
	client := newFlushRecorder()
	handler.ServeHTTP(client, httptest.NewRequest(http.MethodPost, "/resource", strings.NewReader("payload")))

	if got := client.firstBodyFlush(t); got != "first\n" {
		t.Fatalf("body delivered at first flush = %q, want %q", got, "first\n")
	}
}
