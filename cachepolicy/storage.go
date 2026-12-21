package cachepolicy

import (
	"net/http"
	"strings"
)

// CanStoreResponse reports whether a shared cache may store a response with
// the given status and header. varyHeaders are the request headers the cache
// key covers; a response that varies on anything else is not stored. A
// response to an authenticated request is only stored when it explicitly
// permits shared reuse (RFC 9111 section 3.5).
func CanStoreResponse(status int, header http.Header, varyHeaders []string, authenticated bool) bool {
	if !StatusPermitsStorage(status) {
		return false
	}
	cc := parseCacheControl(header)
	return responseIsCacheable(status, header, cc, varyHeaders) && canReuse(cc, authenticated)
}

// StatusPermitsStorage reports whether some response header could make a
// response with this status storable.
func StatusPermitsStorage(status int) bool {
	return status >= http.StatusOK && status < http.StatusMultipleChoices && status != http.StatusPartialContent
}

// CanReuse reports whether a stored response with the given header may answer
// a request. An authenticated request may only reuse a response carrying one
// of the directives RFC 9111 section 3.5 accepts as explicit permission for a
// shared cache: public, must-revalidate, or s-maxage.
func CanReuse(header http.Header, authenticated bool) bool {
	if !authenticated {
		return true
	}
	return canReuse(parseCacheControl(header), true)
}

func canReuse(cc parsedCacheControl, authenticated bool) bool {
	return !authenticated || cc.public || cc.mustRevalidate || cc.hasSMaxAge
}

func responseIsCacheable(status int, header http.Header, cc parsedCacheControl, varyHeaders []string) bool {
	if !isHeuristicallyCacheableStatus(status) && !responseHasExplicitCacheability(header, cc) {
		return false
	}
	if cc.forbidsSharedStorage() {
		return false
	}
	// In a shared cache, cookie-setting responses are user-specific: storing
	// them risks replaying one client's cookies to another.
	if len(header.Values("Set-Cookie")) > 0 {
		return false
	}
	return varyHeadersAllowed(header.Values("Vary"), varyHeaders)
}

func isHeuristicallyCacheableStatus(status int) bool {
	switch status {
	case http.StatusOK, http.StatusNonAuthoritativeInfo, http.StatusNoContent:
		return true
	default:
		return false
	}
}

func responseHasExplicitCacheability(header http.Header, cc parsedCacheControl) bool {
	return cc.public || cc.hasSMaxAge || cc.hasMaxAge || len(header.Values("Expires")) > 0
}

func varyHeadersAllowed(varyValues, varyHeaders []string) bool {
	tokens := commaSeparatedHeaderValues(varyValues)
	if len(tokens) == 0 {
		return true
	}
	allowed := make(map[string]struct{}, len(varyHeaders))
	for _, h := range varyHeaders {
		allowed[strings.ToLower(strings.TrimSpace(h))] = struct{}{}
	}
	for _, token := range tokens {
		if token == "*" {
			return false
		}
		if _, found := allowed[strings.ToLower(token)]; !found {
			return false
		}
	}
	return true
}
