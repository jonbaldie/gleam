package cachepolicy

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

type parsedCacheControl struct {
	noStore        bool
	noCache        bool
	private        bool
	public         bool
	mustRevalidate bool
	onlyIfCached   bool
	hasMaxAge      bool
	maxAge         time.Duration
	hasSMaxAge     bool
	sMaxAge        time.Duration
}

func parseCacheControl(header http.Header) parsedCacheControl {
	var cc parsedCacheControl
	for _, value := range header.Values("Cache-Control") {
		forEachCacheControlDirective(value, func(directive string) {
			recordCacheControlDirective(&cc, directive)
		})
	}
	return cc
}

func recordCacheControlDirective(cc *parsedCacheControl, directive string) {
	name, argument, hasArgument := strings.Cut(directive, "=")
	name = strings.TrimSpace(name)
	recordCacheControlFlag(cc, name, hasArgument)
	recordCacheControlFreshness(cc, name, argument, hasArgument)
}

func recordCacheControlFlag(cc *parsedCacheControl, name string, hasArgument bool) {
	switch {
	case strings.EqualFold(name, "no-store"):
		cc.noStore = true
	case strings.EqualFold(name, "no-cache"):
		cc.noCache = true
	case strings.EqualFold(name, "private"):
		cc.private = true
	case strings.EqualFold(name, "only-if-cached"):
		cc.onlyIfCached = true
	case !hasArgument && strings.EqualFold(name, "public"):
		cc.public = true
	case !hasArgument && strings.EqualFold(name, "must-revalidate"):
		cc.mustRevalidate = true
	}
}

func recordCacheControlFreshness(cc *parsedCacheControl, name, argument string, hasArgument bool) {
	if strings.EqualFold(name, "s-maxage") && !cc.hasSMaxAge {
		cc.hasSMaxAge = true
		cc.sMaxAge = parseDirectiveAge(argument, hasArgument)
		return
	}
	if strings.EqualFold(name, "max-age") && !cc.hasMaxAge {
		cc.hasMaxAge = true
		cc.maxAge = parseDirectiveAge(argument, hasArgument)
	}
}

func parseDirectiveAge(argument string, hasArgument bool) time.Duration {
	if !hasArgument {
		return 0
	}
	age, ok := parseCacheControlAge(argument)
	if !ok {
		return 0
	}
	return age
}

func (cc parsedCacheControl) forbidsSharedStorage() bool {
	return cc.noStore || cc.noCache || cc.private
}

// cacheControlAge reports the first occurrence of the target delta-seconds
// directive. An invalid argument, such as a negative or non-integer value,
// reports a zero age so the response is treated as stale (RFC 9111 section
// 4.2.1).
func cacheControlAge(header http.Header, target string) (time.Duration, bool) {
	cc := parseCacheControl(header)
	if strings.EqualFold(target, "s-maxage") {
		return cc.sMaxAge, cc.hasSMaxAge
	}
	if strings.EqualFold(target, "max-age") {
		return cc.maxAge, cc.hasMaxAge
	}
	return 0, false
}

func parseCacheControlAge(raw string) (time.Duration, bool) {
	raw = strings.TrimSpace(raw)
	if len(raw) >= 2 && raw[0] == '"' && raw[len(raw)-1] == '"' {
		raw = strings.TrimSpace(raw[1 : len(raw)-1])
	}
	seconds, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		return 0, false
	}
	return saturatingSeconds(seconds), true
}

// splitCacheControlValue splits one Cache-Control field value on the commas
// that separate directives. Unlike a plain comma split it leaves the commas
// inside a quoted-string argument in place, so the field-name list in
// `private="X-A, X-B"` stays with its directive (RFC 9111 section 5.2).
func splitCacheControlValue(value string) []string {
	var directives []string
	forEachCacheControlDirective(value, func(directive string) {
		directives = append(directives, directive)
	})
	return directives
}

func forEachCacheControlDirective(value string, fn func(string)) {
	start := 0
	inQuotes := false
	escaped := false
	for i, c := range value {
		switch {
		case escaped:
			escaped = false
		case c == '\\' && inQuotes:
			escaped = true
		case c == '"':
			inQuotes = !inQuotes
		case c == ',' && !inQuotes:
			emitDirective(value[start:i], fn)
			start = i + 1
		}
	}
	emitDirective(value[start:], fn)
}

func emitDirective(raw string, fn func(string)) {
	if directive := strings.TrimSpace(raw); directive != "" {
		fn(directive)
	}
}

func headerContainsToken(values []string, token string) bool {
	for _, value := range commaSeparatedHeaderValues(values) {
		if strings.EqualFold(value, token) {
			return true
		}
	}
	return false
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
