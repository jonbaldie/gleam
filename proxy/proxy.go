package proxy

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jonbaldie/gleam/cache"
	"github.com/jonbaldie/gleam/cachepolicy"
)

func New(origin *url.URL, c cache.Cache, ttl time.Duration) http.Handler {
	return NewWithVaryHeaders(origin, c, ttl, defaultVaryHeaders)
}

func NewWithVaryHeaders(origin *url.URL, c cache.Cache, ttl time.Duration, varyHeaders []string) http.Handler {
	return NewHandler(NewOriginReverseProxy(origin, nil), c, ttl, varyHeaders)
}

// NewHandler wraps an upstream handler with this shared cache. The upstream
// may be any http.Handler: a reverse proxy to a remote origin, or an
// in-process handler. Hijack and Flush on the writers it receives delegate to
// the client's writer.
func NewHandler(upstream http.Handler, c cache.Cache, ttl time.Duration, varyHeaders []string) http.Handler {
	return rejectConnect(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			serveGet(upstream, c, w, r, varyHeaders, ttl)
			return
		}

		serveNonGet(upstream, c, w, r)
	}))
}

// NewOriginReverseProxy is the standard upstream adapter for NewHandler: a
// reverse proxy to a single remote origin. Outbound requests go through
// transport, so callers can set TLS, timeouts or connection pooling; a nil
// transport uses http.DefaultTransport.
func NewOriginReverseProxy(origin *url.URL, transport http.RoundTripper) http.Handler {
	p := &httputil.ReverseProxy{
		Rewrite: func(request *httputil.ProxyRequest) {
			rawQuery := request.In.URL.RawQuery
			request.SetURL(origin)
			request.Out.URL.RawQuery = rawQueryWithOrigin(origin.RawQuery, rawQuery)
			request.SetXForwarded()
			request.Out.Header.Del("Forwarded")
			request.Out.Header.Del("X-Forwarded-Host")
			request.Out.Host = origin.Host
		},
	}
	p.Transport = transport
	return rejectConnect(p)
}

func rawQueryWithOrigin(originQuery, requestQuery string) string {
	if originQuery == "" || requestQuery == "" {
		return originQuery + requestQuery
	}
	return originQuery + "&" + requestQuery
}

func rejectConnect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect {
			http.Error(w, "CONNECT is not supported", http.StatusMethodNotAllowed)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// serveGet answers a GET from the cache when possible, and otherwise forwards
// it upstream, storing the response when it is both storable and copied
// through to the client in full. An only-if-cached request gets a 504 when no
// reusable response can satisfy it instead of being forwarded.
func serveGet(upstream http.Handler, c cache.Cache, w http.ResponseWriter, r *http.Request, varyHeaders []string, ttl time.Duration) {
	onlyIfCached := cachepolicy.OnlyIfCached(r)
	if cachepolicy.ShouldBypass(r) {
		if onlyIfCached {
			w.WriteHeader(http.StatusGatewayTimeout)
			return
		}
		upstream.ServeHTTP(w, r)
		return
	}

	// RFC 9111 section 3.5: a shared cache may only reuse — or store — a
	// response to an authenticated request when the response says so
	// explicitly, whatever the request headers the cache key covers.
	authenticated := cachepolicy.IsAuthenticated(r)

	cacheKey := cacheKeyForRequestWithVaryHeaders(r, varyHeaders)
	if serveCachedMetadata(c, cacheKey, authenticated, w, r) {
		return
	}
	if cachedItem, found := reusableCachedItem(c, cacheKey, authenticated, r); found {
		serveCachedItem(w, r, cachedItem)
		return
	}
	if onlyIfCached {
		w.WriteHeader(http.StatusGatewayTimeout)
		return
	}

	crw := &cacheResponseWriter{ResponseWriter: w, buf: new(bytes.Buffer), status: http.StatusOK, varyHeaders: varyHeaders, authenticated: authenticated}
	upstream.ServeHTTP(crw, r)
	// Reaching here means the upstream returned normally; an abnormal unwind
	// (such as the reverse proxy's http.ErrAbortHandler on a copy error)
	// skips this, and so skips storage too.
	crw.upstreamReturned = true
	if crw.cachedHeader == nil {
		crw.cachedHeader = cache.CloneHeader(crw.ResponseWriter.Header())
	}

	storeResponse(c, cacheKey, crw, ttl)
}

func serveCachedMetadata(c cache.Cache, key string, authenticated bool, w http.ResponseWriter, r *http.Request) bool {
	if len(r.Header.Values("If-None-Match")) == 0 && len(r.Header.Values("If-Modified-Since")) == 0 {
		return false
	}
	metadataCache, ok := c.(cache.MetadataCache)
	if !ok {
		return false
	}
	item, found := metadataCache.GetMetadata(key)
	if !found || !cachepolicy.CanReuse(item.Header, authenticated) || cachepolicy.ExceedsRequestMaxAge(r, item.Header, item.StoredAt, time.Now()) || !cachepolicy.NotModified(r.Header, item.Status, item.Header) {
		return false
	}
	writeCachedNotModified(w, item)
	return true
}

// reusableCachedItem returns the stored entry for a key when this cache may
// answer the request from it: the response may be reused for this request's
// credentials and is not older than the request's max-age bound.
func reusableCachedItem(c cache.Cache, cacheKey string, authenticated bool, r *http.Request) (*cache.CacheItem, bool) {
	cachedItem, found := c.Get(cacheKey)
	if !found {
		return nil, false
	}
	if !cachepolicy.CanReuse(cachedItem.Header, authenticated) {
		return nil, false
	}
	if cachepolicy.ExceedsRequestMaxAge(r, cachedItem.Header, cachedItem.StoredAt, time.Now()) {
		return nil, false
	}
	return cachedItem, true
}

// storeResponse caches the origin's response when it is a complete, storable
// representation this shared cache is allowed to reuse.
func storeResponse(c cache.Cache, cacheKey string, crw *cacheResponseWriter, ttl time.Duration) {
	if !crw.copyComplete() || !crw.storable() {
		return
	}

	receivedAt := time.Now()
	responseTTL, shouldStore := cachepolicy.FreshnessLifetime(crw.cachedHeader, receivedAt, ttl)
	if !shouldStore {
		return
	}
	c.Set(cacheKey, cache.CacheItem{
		Content:  crw.buf.Bytes(),
		Header:   crw.cachedHeader,
		Trailer:  crw.cachedTrailer(),
		Status:   crw.status,
		StoredAt: receivedAt,
	}, responseTTL)
}

// serveNonGet forwards a non-GET request upstream and, when the method
// is unsafe and the response is non-error, invalidates every stored entry
// for the target URI (RFC 9111 section 4.4).
func serveNonGet(upstream http.Handler, c cache.Cache, w http.ResponseWriter, r *http.Request) {
	srw := &statusResponseWriter{ResponseWriter: w, status: http.StatusOK}
	upstream.ServeHTTP(srw, r)

	if cachepolicy.InvalidatesStoredResponses(r.Method, srw.status) {
		c.InvalidatePrefix(cacheBaseKey(r))
	}
}

var defaultVaryHeaders = []string{"Authorization", "Cookie"}

func DefaultVaryHeaders() []string {
	return append([]string(nil), defaultVaryHeaders...)
}

func ParseVaryHeaders(raw string) []string {
	parts := strings.Split(raw, ",")
	headers := make([]string, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	for _, part := range parts {
		name := strings.TrimSpace(part)
		if name == "" {
			continue
		}
		name = http.CanonicalHeaderKey(name)
		if _, found := seen[name]; found {
			continue
		}
		seen[name] = struct{}{}
		headers = append(headers, name)
	}
	return headers
}

// statusResponseWriter observes the origin's response status while streaming
// the response through untouched, so the non-GET path can invalidate the
// cache without buffering the body. Upgrade and flush paths stay live.
type statusResponseWriter struct {
	http.ResponseWriter
	status      int
	headersSent bool
}

func (w *statusResponseWriter) WriteHeader(status int) {
	if w.headersSent {
		// Superfluous on the wire: forward it, but the recorded status
		// stays the one actually sent. 1xx informational responses do
		// not lock the status; the final response still follows them.
		w.ResponseWriter.WriteHeader(status)
		return
	}
	if status >= http.StatusOK {
		w.headersSent = true
	}
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusResponseWriter) Write(b []byte) (int, error) {
	if !w.headersSent {
		w.headersSent = true
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, fmt.Errorf("response writer does not implement http.Hijacker")
	}
	return hijacker.Hijack()
}

func (w *statusResponseWriter) Flush() {
	if !w.headersSent {
		// Flushing sends the final headers with an implicit 200.
		w.WriteHeader(http.StatusOK)
	}
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

type cacheResponseWriter struct {
	http.ResponseWriter
	buf             *bytes.Buffer
	status          int
	cachedHeader    http.Header
	varyHeaders     []string
	authenticated   bool
	capturing       bool
	headersSent     bool
	storableChecked bool
	storableResult  bool
	bodyDiscarded   bool
	// upstreamReturned records that the upstream finished serving without
	// unwinding, and writeErr the failure of any forwarded body write. A
	// response is only a complete representation when both agree the copy ran
	// to completion; storing anything less would poison the cache with a
	// truncated body (RFC 9111 section 3).
	upstreamReturned bool
	writeErr         error
}

func (w *cacheResponseWriter) copyComplete() bool {
	return w.upstreamReturned && w.writeErr == nil && !w.bodyDiscarded
}

func (w *cacheResponseWriter) storable() bool {
	if w.storableChecked {
		return w.storableResult
	}
	return cachepolicy.CanStoreResponse(w.status, w.cachedHeader, w.varyHeaders, w.authenticated)
}

func (w *cacheResponseWriter) WriteHeader(status int) {
	if w.headersSent {
		// net/http sends only the first final status; later calls are
		// superfluous on the wire and must not re-snapshot the stored
		// representation. Informational (1xx) statuses do not lock the
		// snapshot: the final response still follows them.
		w.ResponseWriter.WriteHeader(status)
		return
	}
	if status >= http.StatusOK {
		w.headersSent = true
	}
	w.status = status
	w.cachedHeader = cache.CloneHeader(w.ResponseWriter.Header())
	if w.cachedHeader == nil {
		// CloneHeader maps an empty header to nil; keep a non-nil empty
		// snapshot so "headers sent, none present" stays distinct from
		// "headers not sent yet".
		w.cachedHeader = http.Header{}
	}
	w.storableResult = cachepolicy.CanStoreResponse(w.status, w.cachedHeader, w.varyHeaders, w.authenticated)
	w.storableChecked = true
	w.capturing = w.storableResult
	w.ResponseWriter.WriteHeader(status)
}

func (w *cacheResponseWriter) Write(b []byte) (int, error) {
	if !w.headersSent {
		w.WriteHeader(http.StatusOK)
	}
	if len(b) > 0 && !w.bodyDiscarded {
		if w.capturing {
			w.buf.Write(b)
		} else {
			w.bodyDiscarded = true
			*w.buf = bytes.Buffer{}
		}
	}
	n, err := w.ResponseWriter.Write(b)
	if err != nil && w.writeErr == nil {
		w.writeErr = err
	}
	return n, err
}

func (w *cacheResponseWriter) Header() http.Header {
	return w.ResponseWriter.Header()
}

func (w *cacheResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, fmt.Errorf("response writer does not implement http.Hijacker")
	}
	conn, rw, err := hijacker.Hijack()
	if err == nil {
		// Bytes on the raw connection bypass the wrapper, so anything
		// captured so far is not the complete representation.
		w.bodyDiscarded = true
		*w.buf = bytes.Buffer{}
	}
	return conn, rw, err
}

func (w *cacheResponseWriter) Flush() {
	if !w.headersSent {
		// Flushing sends the final headers: snapshot the implicit status
		// and headers as sent before delegating, as net/http would.
		w.WriteHeader(http.StatusOK)
	}
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (w *cacheResponseWriter) cachedTrailer() http.Header {
	if w.cachedHeader == nil {
		return nil
	}

	trailers := http.Header{}
	addAnnouncedTrailers(trailers, w.cachedHeader.Values("Trailer"), w.ResponseWriter.Header())
	addPrefixedTrailers(trailers, w.ResponseWriter.Header())
	if len(trailers) == 0 {
		return nil
	}
	return trailers
}

func addAnnouncedTrailers(dst http.Header, trailerNames []string, src http.Header) {
	seen := make(map[string]struct{})
	for _, name := range commaSeparatedHeaderValues(trailerNames) {
		canonical := http.CanonicalHeaderKey(name)
		if _, found := seen[canonical]; found {
			continue
		}
		seen[canonical] = struct{}{}
		for _, value := range src.Values(canonical) {
			dst.Add(canonical, value)
		}
	}
}

func addPrefixedTrailers(dst, src http.Header) {
	for key, values := range src {
		name, ok := strings.CutPrefix(key, http.TrailerPrefix)
		if !ok || name == "" {
			continue
		}
		for _, value := range values {
			dst.Add(name, value)
		}
	}
}

// serveCachedItem answers a GET from a cache entry, evaluating the request's
// conditional validators against the stored representation and responding 304
// when they are satisfied.
func serveCachedItem(w http.ResponseWriter, r *http.Request, item *cache.CacheItem) {
	if cachepolicy.NotModified(r.Header, item.Status, item.Header) {
		writeCachedNotModified(w, item)
		return
	}
	writeCachedItem(w, item)
}

func writeCachedItem(w http.ResponseWriter, item *cache.CacheItem) {
	copyCachedHeaders(w, item)
	announceCachedTrailers(w, item)

	w.WriteHeader(item.Status)
	_, _ = w.Write(item.Content)

	for key, values := range item.Trailer {
		for _, value := range values {
			w.Header().Add(key, value)
		}
	}
}

func writeCachedNotModified(w http.ResponseWriter, item *cache.CacheItem) {
	copyCachedHeaders(w, item)
	w.WriteHeader(http.StatusNotModified)
}

func copyCachedHeaders(w http.ResponseWriter, item *cache.CacheItem) {
	for key, values := range item.Header {
		if http.CanonicalHeaderKey(key) == "Age" {
			continue
		}
		for _, value := range values {
			w.Header().Add(key, value)
		}
	}
	// Reuse without revalidation must report how long the response has been
	// held here, rather than replaying the origin's Age (RFC 9111 section 4.2.3).
	w.Header().Set("Age", strconv.FormatUint(cachepolicy.CurrentAge(item.Header, item.StoredAt, time.Now()), 10))
}

func announceCachedTrailers(w http.ResponseWriter, item *cache.CacheItem) {
	raw := w.Header().Values("Trailer")
	if len(raw) == 0 && len(item.Trailer) == 0 {
		return
	}
	seen := make(map[string]struct{}, len(item.Trailer))
	announced := make([]string, 0, len(item.Trailer))
	for _, token := range commaSeparatedHeaderValues(raw) {
		announced = appendUniqueTrailerToken(announced, seen, token)
	}
	for name := range item.Trailer {
		announced = appendUniqueTrailerToken(announced, seen, name)
	}
	if len(announced) == 0 {
		w.Header().Del("Trailer")
		return
	}
	w.Header().Set("Trailer", strings.Join(announced, ", "))
}

func appendUniqueTrailerToken(dst []string, seen map[string]struct{}, token string) []string {
	canonical := http.CanonicalHeaderKey(token)
	if _, found := seen[canonical]; found {
		return dst
	}
	seen[canonical] = struct{}{}
	return append(dst, token)
}

func commaSeparatedHeaderValues(values []string) []string {
	var parts []string
	for _, value := range values {
		for _, part := range strings.Split(value, ",") {
			part = strings.TrimSpace(part)
			if part != "" {
				parts = append(parts, part)
			}
		}
	}
	return parts
}

// cacheBaseKey is the host+URI portion shared by a URI's exact cache key and
// every vary-variant key derived from it. RequestURI keeps origin-form and
// absolute-form targets for the same effective request URI on the same key.
// RFC 9110 section 4.2.3 requires the host component of the target URI
// authority to be normalized to lowercase. The path receives the matching
// RFC 3986 section 6.2.2 normalization — percent-encoded unreserved
// characters decode, remaining percent-encodings use uppercase hex, and dot
// segments are removed — so equivalent spellings of one resource share a key
// and an invalidation scope. The query stays bytewise.
func cacheBaseKey(r *http.Request) string {
	return strings.ToLower(r.Host) + "#" + normalizeRequestURIPath(r.URL.RequestURI())
}

func normalizeRequestURIPath(requestURI string) string {
	path, query, hasQuery := strings.Cut(requestURI, "?")
	normalized := removeDotSegments(decodeUnreservedEscapes(path))
	if hasQuery {
		return normalized + "?" + query
	}
	return normalized
}

// decodeUnreservedEscapes decodes percent-encoded unreserved characters
// (RFC 3986 section 2.3) and uppercases the hex of every remaining escape,
// so /%72es is /res and /a%2fb is /a%2Fb. Malformed escapes pass through.
func decodeUnreservedEscapes(path string) string {
	if !strings.Contains(path, "%") {
		return path
	}
	const upperHex = "0123456789ABCDEF"
	var out strings.Builder
	out.Grow(len(path))
	n := len(path)
	for i := 0; i < n; {
		if v, ok := escapeValueAt(path, i); ok {
			if isUnreservedByte(v) {
				out.WriteByte(v)
			} else {
				out.WriteByte('%')
				out.WriteByte(upperHex[v>>4])
				out.WriteByte(upperHex[v&0xF])
			}
			i += 3
			continue
		}
		out.WriteByte(path[i])
		i++
	}
	return out.String()
}

// escapeValueAt decodes the percent-escape at path[i], if one is present.
func escapeValueAt(path string, i int) (byte, bool) {
	if path[i] != '%' || i+2 >= len(path) {
		return 0, false
	}
	hi, okHi := hexDigitValue(path[i+1])
	lo, okLo := hexDigitValue(path[i+2])
	if !okHi || !okLo {
		return 0, false
	}
	return hi<<4 | lo, true
}

func hexDigitValue(c byte) (byte, bool) {
	switch {
	case '0' <= c && c <= '9':
		return c - '0', true
	case 'a' <= c && c <= 'f':
		return c - 'a' + 10, true
	case 'A' <= c && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}

func isUnreservedByte(v byte) bool {
	switch {
	case 'A' <= v && v <= 'Z', 'a' <= v && v <= 'z', '0' <= v && v <= '9':
		return true
	}
	switch v {
	case '-', '.', '_', '~':
		return true
	}
	return false
}

// removeDotSegments is the RFC 3986 section 5.2.4 algorithm. Unlike
// path.Clean it preserves empty segments and a trailing slash, so /a/ and
// /a stay distinct while /a/./b and /a/../b name /a/b and /b.
func removeDotSegments(path string) string {
	output := ""
	input := path
	for input != "" {
		if next, nextOutput, handled := stripDotSegmentPrefix(input, output); handled {
			input, output = next, nextOutput
			continue
		}
		segment, rest := firstPathSegment(input)
		output += segment
		input = rest
	}
	return output
}

// stripDotSegmentPrefix applies the RFC 3986 dot-segment rules for the
// front of the remaining input, reporting whether a rule fired.
func stripDotSegmentPrefix(input, output string) (string, string, bool) {
	switch {
	case strings.HasPrefix(input, "../"):
		return input[3:], output, true
	case strings.HasPrefix(input, "./"):
		return input[2:], output, true
	case strings.HasPrefix(input, "/./"):
		return "/" + input[3:], output, true
	case input == "/.":
		return "/", output, true
	case strings.HasPrefix(input, "/../"):
		return "/" + input[4:], removeLastPathSegment(output), true
	case input == "/..":
		return "/", removeLastPathSegment(output), true
	case input == "." || input == "..":
		return "", output, true
	}
	return input, output, false
}

// firstPathSegment splits off the first path segment of input, including
// its leading slash if present, as the RFC 3986 algorithm moves it verbatim.
func firstPathSegment(input string) (segment, rest string) {
	start := 0
	if input[0] == '/' {
		start = 1
	}
	if idx := strings.IndexByte(input[start:], '/'); idx >= 0 {
		return input[:start+idx], input[start+idx:]
	}
	return input, ""
}

func removeLastPathSegment(path string) string {
	if idx := strings.LastIndexByte(path, '/'); idx >= 0 {
		return path[:idx]
	}
	return ""
}

// Include configured request headers in the cache key so one caller's GET
// response is not served to another caller with different cache-relevant
// request metadata.
func cacheKeyForRequest(r *http.Request) string {
	return cacheKeyForRequestWithVaryHeaders(r, defaultVaryHeaders)
}

func cacheKeyForRequestWithVaryHeaders(r *http.Request, varyHeaders []string) string {
	base := cacheBaseKey(r)
	if len(r.Header) == 0 || len(varyHeaders) == 0 {
		return base
	}

	var signature strings.Builder
	for _, name := range varyHeaders {
		values := r.Header.Values(name)
		if len(values) == 0 {
			continue
		}
		values = append([]string(nil), values...)
		sort.Strings(values)
		safeName := escapeVarySignatureComponent(name)
		signature.WriteString(safeName)
		signature.WriteByte(':')
		escapedValues := make([]string, len(values))
		for i, val := range values {
			escapedValues[i] = escapeVarySignatureComponent(val)
		}
		signature.WriteString(strings.Join(escapedValues, "\x00"))
		signature.WriteByte('\n')
	}
	if signature.Len() == 0 {
		return base
	}

	sum := sha256.Sum256([]byte(signature.String()))
	return base + "#h=" + hex.EncodeToString(sum[:])
}

// escapeVarySignatureComponent escapes backslash first, then the signature
// separators, so literal backslash sequences and embedded separators cannot
// collide with encoded bytes.
func escapeVarySignatureComponent(s string) string {
	s = strings.ReplaceAll(s, "\\", "\\\\")
	s = strings.ReplaceAll(s, "\n", "\\n")
	s = strings.ReplaceAll(s, "\x00", "\\0")
	s = strings.ReplaceAll(s, ":", "\\:")
	return s
}
