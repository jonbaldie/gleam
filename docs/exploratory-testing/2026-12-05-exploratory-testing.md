# Exploratory testing: 2026-12-05

- Build: `origin/main` at `8316009` (v0.3.1), Go 1.26.3 darwin/arm64. `go build -mod=readonly` wrote `.et-bin/gleam` (`cac03bfa92d35cdec0fdee9b40700b829f8e071298205403dbd991a53f5d5a1a`). The v0.3.0 binary used for the upgrade journey is `.et-bin/gleam-v0.3.0` (`b1c470305432aa779e6ab7ab67c432a7b02e56fa48d53aa5c6d5645955f9cb13`).
- Interface: the Gleam binary over loopback HTTP, configured with `ORIGIN_URL`, `PORT`, `TTL_MINUTES`, `CACHE_TYPE`, `REDIS_URL`, and `CACHE_VARY_HEADERS`. Origins were local Python processes except one public HTTPS check. Redis was 8.6.0 on loopback.
- Evidence: [build](evidence/2026-12-05/build.txt), [static journey](evidence/2026-12-05/j1-static.txt), [Redis journey](evidence/2026-12-05/j2-redis.txt), [freshness journey](evidence/2026-12-05/j3-freshness.txt), [replays](evidence/2026-12-05/replay-outage.txt), and the driving scripts in the same directory. No GitHub issues were filed.

## Results

No bugs were confirmed. Five first-run failures and one extra probe failed because the driver looked up the wrong header, requested a path the origin does not serve, did not hold an expired entry against a dead origin, or had its cleanup owner kill Gleam. Each was replayed from a fresh origin and Gleam. The replays matched the documented or RFC 9111 expectation. Open issues [#96](https://github.com/jonbaldie/gleam/issues/96), [#118](https://github.com/jonbaldie/gleam/issues/118), and [#134](https://github.com/jonbaldie/gleam/issues/134) were not reproduced and were not refiled. Closed cache, Host, Range, Vary, and trailer issues were not refiled.

### Static pages through the memory cache

The goal was to put Gleam in front of an origin, cache ordinary GETs, and still forward the requests the README does not treat as cache hits.

Invalid `CACHE_TYPE` and `ORIGIN_URL` exited 1 with the validation message before listening. A repeated GET of `/page` hit the origin once. The third response, one second later, had `Age: 1`. A different query string was a separate entry. The encoded query and `X-Request-Id` reached the origin, and the origin saw its own host, not Gleam's listen port.

HEAD after a cached GET had an empty body and did not force another GET. HEAD before any GET also left the following GET body intact (`page-v1 q=`); both HEAD requests reached the origin, so HEAD itself was not stored. A `Range: bytes=0-3` response was 206 with body `0123`, and the next full GET was still `0123456789`. With no `CACHE_VARY_HEADERS`, two `Accept-Language` values were not cross-served (three origin hits). With `CACHE_VARY_HEADERS=Accept-Language`, `en`, `fr`, and a missing language stayed separate, and each repeat was a cache hit (`Age: 0`, three origin hits). A `Set-Cookie` response was fetched twice. An empty `CACHE_VARY_HEADERS` reused one response for two different cookies.

A successful POST forwarded its body and the next GET missed. A POST that the origin answered 500 left the cached GET in place: the replay origin count stayed 1 and the follow-up response still had `Age`. That matches RFC 9111 section 4.4, which invalidates on a non-error response to an unsafe method, and `cachepolicy.InvalidatesStoredResponses`. DELETE of that URI did miss. A 404 could be followed by a real path. A 302 was returned twice and not stored. An announced trailer checksum was present on the direct origin response and on both proxied responses, and the second proxied response still contained the body. That transcript has no `Age` header and no origin count, so it does not show that the second response was a cache hit. A request path containing an encoded newline stayed on one log line.

`https://example.com/` through Gleam returned 200 and 577 bytes twice. The `Age: 3376` value was already on the first response, with `Cf-Cache-Status: HIT`, so it came from the origin side rather than from Gleam inventing a large age.

### Shared Redis cache, including an upgrade

The goal was for two Gleam processes to share one Redis cache, for a GET to reach the origin when Redis is down, and for v0.3.1 to read an entry written by v0.3.0, as the [README](../../README.md) says.

An invalid `REDIS_URL` exited 1. The second process served the first process's entry without another origin hit. A replayed conditional request on a v0.3.1 entry is a 304 with an empty body, the stored `ETag`, and no `Content-Length`; the next GET on the same connection still returned the body, and the origin count stayed 1. The first attempt never sent `If-None-Match` because the driver looked up `ETag` while the response key was `Etag`. The two first-run checks that then compared `None` with `None` are not evidence. The replay is. `If-Modified-Since` after the stored `Last-Modified` was a 304. An earlier `If-Modified-Since` was a 200 from cache. A nonmatching `If-None-Match` (`"nope"`) sent with an `If-Modified-Since` that alone would be a 304 returned 200 from cache, and the origin count stayed 1. Two `Last-Modified` fields were not treated as a 304. A missing `only-if-cached` entry was 504.

A POST through the second process invalidated the entry seen by the first. After a process restart the Redis entry was still served. Stopping Redis did not hang the next GET through the already-running Gleam: it reached the origin in 155ms. The check that caching resumed started a new Gleam against a new Redis port. Recovery of that already-running process after its original Redis returns is unexplored.

v0.3.0 stored `/legacy`. v0.3.1 read that entry immediately, origin count still 1, and answered a conditional 304 with `Age: 0`. A separate replay waited three seconds and sent an unconditional GET; v0.3.1 served the same body with `Age: 3`, and the origin count was still 1. v0.3.0 treated a v0.3.1 entry as a miss (origin count 2) and still served its own older entry (count 1). That is the mixed-version traffic increase the README describes, not a new failure.

### Freshness when the origin is down

The goal was to keep serving a fresh entry for the configured TTL, to stop serving it when that TTL or an explicit `max-age` has passed, and to fail quickly rather than hang if the origin is dead.

`TTL_MINUTES=0` exited 1. A bare `max-age` and a repeated `Expires` field were not stored for the one-minute configured TTL (two origin hits, no `Age` on the second). `max-age=2` expired before that TTL. A heuristic entry was still fresh at three seconds (`Age: 3`). After 65.7 seconds the same URI was fetched from the origin again: those two requests were two origin hits, and the second response had no `Age`. Gleam stayed up through that wait.

The first freshness wait is not evidence of a product failure. The follow-up request got connection refused after 66.0 seconds. The cleanup owner log records `heartbeat-stale 99999` and then `stop process 30529`, which is the recovered Gleam from that run ([owner log](evidence/2026-12-05/cleanup-owner.txt)). The replay used an atomic heartbeat.

A fresh heuristic hit still returned 200 with `Age: 3` after the origin process was killed. `Cache-Control: no-cache` then returned 502 in 1ms, and Gleam logged `dial tcp ... connection refused`. An entry past `max-age=2` also returned 502 in 1ms rather than the cached body. `only-if-cached` still served the fresh entry. A new Gleam, pointed at a replacement origin on a new port, missed once and then cached. Recovery of the already-running Gleam after its original origin returns is unexplored.

The earlier origin-down attempts are not evidence of serving a stale entry. In the first run, `/short` came back with `Age: 1` and `max-age=2` because the expiry check had just stored a new entry; that was a fresh cache hit. Its `no-cache` response had no `Age` and a new `Date`, and the origin had not been confirmed dead. In the thread-shutdown replay, the accept port was closed and `/short` then returned 200 with no `Age` and a new `Date`, which is an origin response on the connection Gleam already held, not a cache hit. The killed-process replay is the one that counts.

## Rejected candidates

| Observation | Why it is not a bug |
| --- | --- |
| First-run POST 500 looked like an invalidation miss | The check expected origin count 3. Count stayed 2, which is a cache hit. Replay: count stayed 1, body unchanged, `Age` present. |
| First-run conditional request errored | Driver sent a missing `If-None-Match`. Replay on one connection: 304, empty body, `ETag` present, no `Content-Length`, following GET body intact, origin count 1. |
| `no-cache` and expired `max-age` returned 200 during origin-down attempts | First `/short` was a fresh cache hit (`Age: 1` after a refresh). The thread-shutdown replay's no-`Age` 200 came from a pooled origin connection. After `SIGKILL`, both requests were 502 within 1ms. |
| Heuristic entry did not expire after 66 seconds | The follow-up connection was refused. The owner log shows `heartbeat-stale 99999` and then a stop of that Gleam. Replay: process stayed up, two origin hits, new response had no `Age`. |
| Configured `Accept-Language` returned `no-such-path` | The probe requested `/vary`. The origin serves `/vary-lang`. Replay on that path kept the three variants separate. |
| v0.3.0 entry might be served with `Age: 0` | After three seconds of residence, v0.3.1 reported `Age: 3`. |

## Limits

Not exercised: the Go cache and proxy libraries, Docker, authenticated or TLS Redis, concurrent misses ([#118](https://github.com/jonbaldie/gleam/issues/118)), the default `Authorization,Cookie` vary list, request bodies larger than the small fixtures, browsers, and non-loopback clients. Recovery of an already-running Gleam after its original Redis or origin comes back is also unexplored; the recovery checks started a new process against a new port. The 2026-11-06 pass already covered bearer-token reuse and the default cookie vary. No journey was blocked. No usability failure was observed; every Gleam process accepted its next request after the startup log line.
