# Gleam

Gleam is a lightweight, configurable reverse proxy with built-in caching capabilities.

## Features

- Reverse proxy functionality
- In-memory or Redis caching for GET requests
- Configurable via environment variables
- Simple and efficient design

## Configuration

Set the following environment variables to configure Gleam:

- `ORIGIN_URL`: Backend server URL (default: https://httpbin.org)
- `TTL_MINUTES`: Cache entry time-to-live in minutes (default: 5)
- `PORT`: Port to run Gleam on (default: 8080)
- `REDIS_URL`: Redis URL (optional, default: redis://localhost:6379/0)
- `CACHE_TYPE`: Set to 'memory' or 'redis' (default: memory)
- `CACHE_VARY_HEADERS`: Comma-separated request headers to include in cache keys (default: Authorization,Cookie; set to an empty string to ignore request headers)

## Usage

1. Set environment variables as needed
2. Run the application: `go run gleam.go`
3. Access your origin server through Gleam

Gleam will cache GET requests and serve cached responses when available, improving response times and reducing load on your origin server.

As a shared cache, Gleam will not reuse a response for a request carrying an `Authorization` header unless that response explicitly permits shared caching with `Cache-Control: public`, `must-revalidate`, or `s-maxage` (RFC 9111 section 3.5).

## Develop in Docker

The build needs internet access. Run both commands from the repository root.

```sh
docker build -f dev.Dockerfile -t gleam-dev .
docker run --rm gleam-dev
```

The image compiles common Go dependencies before it copies the source into
`/workspace`. Its default command, `./scripts/test-dev.sh`, builds Gleam, runs
the pinned linter, and tests all packages against a temporary Redis server.
A separate Go program imports the local module into a fresh module cache.
It checks the image's downloads against `go.sum`. You can run the checks
offline with `docker run --rm --network none gleam-dev`.

To test local edits without a rebuild, mount the repository read-only.
Rebuild the image when you change tools or dependencies.

```sh
docker run --rm -v "$PWD:/workspace:ro" gleam-dev
```

To work on the image's copy, run `docker run --rm -it gleam-dev bash`.
Run `./scripts/test-dev.sh` in the shell to repeat the checks. Changes to
this copy disappear when you exit.

To start the proxy with its default memory cache, run the following command.
Open [localhost:8080](http://localhost:8080) to send a request.

```sh
docker run --rm -p 127.0.0.1:8080:8080 gleam-dev go run .
```

## Linting

The repository lint gate is:

```bash
./bin/golangci-lint run --build-tags=gms_pure_go ./...
```

Verified install/runtime path in a fresh environment:

```bash
./scripts/install-golangci-lint.sh
./bin/golangci-lint run --build-tags=gms_pure_go ./...
```

Notes:

- `./scripts/install-golangci-lint.sh` downloads the pinned `v2.13.2` release tarball directly from the golangci-lint releases page instead of piping a mutable installer script from `HEAD`.
- The installer verifies the downloaded archive against a platform-specific SHA-256 digest before extracting or executing it.
- Running the installed binary uses the patched Go `1.26.12` toolchain selected by `go.mod`.

## Security checks

Run the advisory-backed source vulnerability scan and focused security
regression tests locally:

```bash
go run golang.org/x/vuln/cmd/govulncheck@v1.1.4 -mode=source ./...
python3 -m unittest discover -s scripts/tests -v
```

CI actions are pinned to immutable commit IDs, installed Go tools are pinned to
versions, and the golangci-lint installer verifies the official release archive
against a platform-specific SHA-256 digest before executing it. Docker Hub
publishing runs in a fresh job only after the quality gates pass.

Gleam rejects HTTP `CONNECT` requests because it proxies ordinary origin
requests rather than serving as a tunnel. Origin startup errors and logs omit
credentials, paths, and query values. Redis error logs correlate entries with a
one-way cache-key identifier instead of logging request URIs.

## Docker

There is a Docker image maintained as `jonbaldie/gleam`. 

Here's a sample usage, proxying requests to my personal site on port 80:

```bash
docker run --rm -p 80:80 -e ORIGIN_URL=https://www.jonbaldie.com -e PORT=80 jonbaldie/gleam
```

## Go packages

Use `go get github.com/jonbaldie/gleam@v0.3.0` to fetch the module. Import packages such as `github.com/jonbaldie/gleam/cache` and `github.com/jonbaldie/gleam/proxy`. Users of the old `jonbaldie/gleam` import path must update their imports.

## Memory cache

The memory cache scans for expired entries once per minute. A scan removes expired entries. Scheduling and lock contention can delay a scan. A request also removes an expired entry when it accesses the entry.

Library callers can create a cache with `cache.NewMemoryCache()`. Call `Close` when it is no longer needed. This stops the scan worker. Cache operations remain available, but scans stop. The server calls `Close` when its listen call returns.

## Redis

This is one of my favourite features of Gleam. By setting `CACHE_TYPE=redis` and `REDIS_URL=redis://{username}:{password}@{hostname}:{port}/{database}` Gleam will cache your HTTP requests in Redis. 

Library callers can create a Redis cache with `cache.NewRedisCache(redisURL)`. The constructor returns an error for an invalid URL. Call `Close` when the cache is no longer needed. Gleam uses [version 8 of go-redis](https://github.com/redis/go-redis?tab=readme-ov-file#connecting-via-a-redis-url) to parse Redis URLs.

New Redis entries store metadata and body in one value with one TTL. Matching conditional requests read only the metadata. A full read checks a body checksum. A metadata-only read checks the metadata and stored lengths, but cannot detect a same-length change to the body without reading it. Redis and its writers must preserve the stored body for metadata-only responses.

New readers can read entries written by older versions. Older readers treat the new format as a cache miss and may replace it with an old-format entry. During an upgrade, mixed-version deployment, or rollback, this can increase origin traffic until entries are replaced or expire. Old-format entries use a full read for conditional requests, as do entries whose encoded metadata exceeds 16 MiB.

## Exploratory testing

Reports from hands-on testing passes, with replay steps and evidence, live in [`docs/exploratory-testing/`](docs/exploratory-testing/). Latest: [2026-12-05](docs/exploratory-testing/2026-12-05-exploratory-testing.md).

## Naming

I like Varnish but the configuration for it is a nightmare, and much of the documentation is decades old. Gleam intends to take on much of the critical functionality with a much easier configuration experience. 

## Disclaimer

Gleam is intended for an origin server that presents static contents, or static contents determined by the URL accessed. It is not recommend to use Gleam to cache the contents of, say, a logged-in dashboard where the data is dynamic or determined by sessions.  
