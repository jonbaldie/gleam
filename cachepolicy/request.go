package cachepolicy

import (
	"net/http"
	"strings"
	"time"
)

// ShouldBypass reports whether a GET must go straight to the origin without
// either a cache lookup or storage. Request no-store forbids both (RFC 9111
// section 5.2.1.5); no-cache demands revalidation this cache does not perform;
// upgrades and ranges are not interchangeable with a full GET.
func ShouldBypass(r *http.Request) bool {
	cc := parseCacheControl(r.Header)
	return cc.noStore || isUpgradeRequest(r) || cc.noCache || hasPragmaNoCache(r) || requestHasRange(r)
}

// hasPragmaNoCache reports whether a legacy HTTP/1.0 Pragma: no-cache request
// must be treated as Cache-Control: no-cache (RFC 9111 section 5.4). Pragma is
// ignored when the request carries a Cache-Control header field.
func hasPragmaNoCache(r *http.Request) bool {
	if len(r.Header.Values("Cache-Control")) > 0 {
		return false
	}
	return headerContainsToken(r.Header.Values("Pragma"), "no-cache")
}

// ExceedsRequestMaxAge reports whether a stored response must not be reused
// for this request because its current age is greater than the request's
// Cache-Control max-age bound (RFC 9111 section 5.2.1.1). A bound of zero —
// including an invalid or argument-less directive, which the parser maps to
// zero — demands revalidation, which this cache does not perform.
func ExceedsRequestMaxAge(r *http.Request, storedHeader http.Header, storedAt, now time.Time) bool {
	cc := parseCacheControl(r.Header)
	if !cc.hasMaxAge {
		return false
	}
	if cc.maxAge == 0 {
		return true
	}
	return CurrentAge(storedHeader, storedAt, now) > uint64(cc.maxAge/time.Second)
}

// OnlyIfCached reports whether the request asks to be answered from storage or
// not at all (RFC 9111 section 5.2.1.7).
func OnlyIfCached(r *http.Request) bool {
	return parseCacheControl(r.Header).onlyIfCached
}

// IsAuthenticated reports whether the request carries Authorization
// credentials, which restrict what a shared cache may store and reuse for it
// (RFC 9111 section 3.5).
func IsAuthenticated(r *http.Request) bool {
	for _, value := range r.Header.Values("Authorization") {
		if strings.TrimSpace(value) != "" {
			return true
		}
	}
	return false
}

// InvalidatesStoredResponses reports whether a response with the given status
// to a request with the given method invalidates the stored responses for its
// target URI: a non-error (2xx or 3xx) response to an unsafe method (RFC 9111
// section 4.4).
func InvalidatesStoredResponses(method string, status int) bool {
	return isUnsafeMethod(method) && isNonErrorResponse(status)
}

func isUpgradeRequest(r *http.Request) bool {
	return headerContainsToken(r.Header.Values("Connection"), "upgrade") && r.Header.Get("Upgrade") != ""
}

// Range requests select a partial representation, so their responses are not
// interchangeable with a full GET's: bypass the cache in both directions
// rather than keying on the Range header.
func requestHasRange(r *http.Request) bool {
	return len(r.Header.Values("Range")) > 0
}

// RFC 9110 section 9.2.1: GET, HEAD, OPTIONS, and TRACE are safe; other
// methods, including those whose safety is unknown, are unsafe (RFC 9111
// section 4.4).
func isUnsafeMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodTrace:
		return false
	default:
		return true
	}
}

func isNonErrorResponse(status int) bool {
	return status >= http.StatusOK && status < http.StatusBadRequest
}
