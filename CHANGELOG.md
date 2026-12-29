# Changelog

All notable changes to this project will be documented here.

Format follows [Keep a Changelog](https://keepachangelog.com/en/1.0.0/). This project uses [Semantic Versioning](https://semver.org/).

## [v0.3.2] — 2026-12-29

### Added
- Add a standalone development image that builds, lints, and tests Gleam with an isolated Redis server and an external module consumer (#155, #156).
- Document the 2026-12-05 exploratory testing journeys and evidence for memory caching, Redis upgrades, and origin freshness (#154).

### Changed
- Evaluate cached trailer announcements and configured `Vary` headers with linear-time lookups instead of repeated scans (#157, #162, #165, #167).
- Parse `Cache-Control` once per cache-policy evaluation and reuse the response storability decision to avoid repeated parsing and allocations (#158, #168).
- Index in-memory cache keys by prefix so invalidation scales with matching entries instead of the total cache size (#159, #169).

### Fixed
- Deduplicate repeated `Trailer` declarations during response capture and replay, preventing duplicate stored and emitted trailer values (#161, #164).

### Security
- Bound Redis codec count validation and upfront allocations so malformed or crafted cache entries cannot trigger disproportionate allocation amplification (#163, #166).

## [v0.3.1] — 2026-11-29

### Added
- `cache.MetadataCache`, an optional interface for reading a live entry without its body (#142, #152).

### Fixed
- Answer matching conditional requests for Redis-cached entries without reading the body from Redis. New Redis entries use a new value format; older versions treat them as cache misses, so mixed-version deployments or rollbacks can increase origin traffic until entries expire or are replaced (#142, #152).

## [v0.3.0] — 2026-11-05

### Changed
- Change the Go module path from `jonbaldie/gleam` to `github.com/jonbaldie/gleam`. Existing users of the old path must update their imports (#148).

### Fixed
- Allow external Go modules to fetch and import the cache and proxy packages by their GitHub paths (#148).

## [v0.2.0] — 2026-11-05

### Changed
- Move the memory and Redis cache backends into the `cache` package. `cache.NewRedisCache` returns an error for an invalid URL. Remove the exported `codec` package; callers importing it must migrate (#94, #146).

### Fixed
- Stream uncacheable responses without retaining their bodies in the cache buffer. Otherwise cacheable bodies remain unbounded (#106, #145).

## [v0.1.11] — 2026-10-31

### Fixed
- Sweep expired memory cache entries even when the cache is idle (#114, #143).

## [v0.1.10] — 2026-10-28

### Added
- Export `proxy.NewOriginReverseProxy` to allow a custom upstream transport (#138).

### Fixed
- Treat bare `max-age` and `s-maxage` directives as stale (#128, #131).
- Ignore `If-Modified-Since` when `Last-Modified` has multiple members (#129, #133).

### Changed
- Extract HTTP cache rules into the `cachepolicy` package (#95, #127).

## [v0.1.9] — 2026-10-01

### Added
- `proxy.NewHandler` accepts any upstream `http.Handler`; `New` and `NewWithVaryHeaders` keep their signatures and delegate to it (#105, #120).

### Fixed
- Treat invalid `max-age` and `s-maxage` arguments as already stale instead of caching for the configured TTL; the first occurrence of each directive now applies (#122, #123).
- Check cacheability of, and keep headers on, responses whose upstream handler returns without calling `WriteHeader` or `Write` (#121, #124).

## [v0.1.8] — 2026-09-28

### Fixed
- Escape request paths in request logs so encoded CR/LF bytes cannot forge log lines (#113, #117).
- Forward the configured origin's `Host` header upstream instead of the client's (#112, #116).
- Answer `If-None-Match` with 304 only for cached 200 responses (#108, #110).
- Treat responses with more than one `Expires` header field as already expired (#107, #109).

## [v0.1.7] — 2026-09-24

### Fixed
- Respond with 504 Gateway Timeout for unsatisfied `only-if-cached` requests without contacting origin (#101, #103).
- Normalize absolute-form request targets so unsafe requests invalidate cached responses correctly (#100, #102).

### Changed
- The `Cache` contract now assigns entry expiry to the backend: `Set` keeps an entry no longer than its ttl and `Get` returns only live entries. `CacheItem.Expiration` is removed; the Redis wire format keeps its slot, written as zero, so entries stay readable across versions (#97, #99).

## [v0.1.6] — 2026-09-21

### Fixed
- Ignore `If-Modified-Since` for cached non-200 responses (#87, #93).
- Subtract origin age from heuristic freshness lifetime (#88, #90).
- Normalize `Host` header case in cache keys (#82, #85).
- Honor qualified `Cache-Control` `private` and `no-cache` directives (#81, #84).
- Require explicit cacheability before storing non-heuristic statuses such as 201 and 202 (#80, #83).
- Treat invalid or zero `Expires` headers as already expired (#78).

## [v0.1.5] — 2026-09-11

### Fixed
- Reject `TTL_MINUTES` values that overflow into negative durations (#68, #73).
- Ignore `If-Modified-Since` on cached GETs when the field contains more than one member (#77, #79).
- Require explicit permission before reusing authenticated responses (#67, #72).
- Account for the origin's age when caching GET responses (#66, #71).
- Report an `Age` header on cached GET responses (#70).
- Never cache a GET whose upstream copy did not complete (#69).
- Invalidate cached GETs after successful unsafe requests (#65).
- Honor origin response freshness when caching (#64).
- Return 304 for cached GET responses when `If-Modified-Since` is satisfied (#62).
- Honor wildcard `If-None-Match` without a cached ETag (#61).

### Changed
- Cap local Mutago runs at one worker (#63, #74).

## [v0.1.4] — 2026-09-10

### Fixed
- Evict expired entries from SimpleCache on access so they do not accumulate indefinitely (#39, #49).
- Preserve unannounced HTTP trailers on cached responses (#40, #51).
- Return 304 Not Modified for cached GET when If-None-Match matches the cached ETag (#41, #52).

### Changed
- Pin the module, Docker image, and lint runtime to patched Go 1.25.13 (#42, #53).

## [v0.1.3] — 2026-09-09

### Fixed
- Honor request `Cache-Control: no-store` by skipping cache lookups and storage (#38, #48).
- Do not store responses with `Cache-Control: no-cache` without revalidation (#37, #47).
- Do not store responses with `Cache-Control: private` or `Set-Cookie` in shared cache (#36, #46).
- Bypass cache for `Range` requests and never cache `206 Partial Content` responses (#35, #45).
- Do not cache origin responses with unconfigured `Vary` headers (#34, #44).

### Changed
- Make `CLAUDE.md` a symlink to `AGENTS.md` (#43).
- Pin `mutago` to v2.10.1 in the mutation testing CI gate (#48).

## [v0.1.2] — 2026-08-27

### Fixed
- Preserve HTTP trailers on cached responses instead of promoting trailer values to ordinary headers (#27, #33).
- Allow GET protocol upgrade requests to pass through the reverse proxy path instead of failing with `502 Bad Gateway` (#28, #33).
- Do not store responses marked `Cache-Control: no-store` (#29, #33).
- Send request `Cache-Control: no-cache` traffic to origin instead of serving it from cache (#30, #33).
- Do not reuse responses marked `Vary: *` (#31, #33).

## [v0.1.1] — 2026-08-27

### Fixed
- Bound cache-key header normalization to configured vary headers instead of all incoming request headers (#32).

### Added
- Add `CACHE_VARY_HEADERS` environment variable with default `Authorization,Cookie` (#32).

## [v0.1.0] — 2026-06-25

### Added
- Extract Codec seam for RedisCache serialization (#9).

[v0.1.0]: https://github.com/jonbaldie/gleam/releases/tag/v0.1.0
[v0.1.1]: https://github.com/jonbaldie/gleam/compare/v0.1.0...v0.1.1
[v0.1.2]: https://github.com/jonbaldie/gleam/compare/v0.1.1...v0.1.2
[v0.1.3]: https://github.com/jonbaldie/gleam/compare/v0.1.2...v0.1.3
[v0.1.4]: https://github.com/jonbaldie/gleam/compare/v0.1.3...v0.1.4
[v0.1.5]: https://github.com/jonbaldie/gleam/compare/v0.1.4...v0.1.5
[v0.1.6]: https://github.com/jonbaldie/gleam/compare/v0.1.5...v0.1.6
[v0.1.7]: https://github.com/jonbaldie/gleam/compare/v0.1.6...v0.1.7
[v0.1.8]: https://github.com/jonbaldie/gleam/compare/v0.1.7...v0.1.8
[v0.1.9]: https://github.com/jonbaldie/gleam/compare/v0.1.8...v0.1.9
[v0.1.10]: https://github.com/jonbaldie/gleam/compare/v0.1.9...v0.1.10
[v0.1.11]: https://github.com/jonbaldie/gleam/compare/v0.1.10...v0.1.11
[v0.2.0]: https://github.com/jonbaldie/gleam/compare/v0.1.11...v0.2.0
[v0.3.0]: https://github.com/jonbaldie/gleam/compare/v0.2.0...v0.3.0
[v0.3.1]: https://github.com/jonbaldie/gleam/compare/v0.3.0...v0.3.1
[v0.3.2]: https://github.com/jonbaldie/gleam/compare/v0.3.1...v0.3.2
