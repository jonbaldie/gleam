FROM golang:1.25.13-bookworm

RUN apt-get update \
    && apt-get install -y --no-install-recommends python3 redis-server redis-tools \
    && rm -rf /var/lib/apt/lists/* \
    && useradd -m -s /bin/bash gleam \
    && install -d -o gleam -g gleam /workspace

WORKDIR /workspace
COPY --chown=gleam:gleam scripts/install-golangci-lint.sh scripts/
RUN BIN_DIR=/usr/local/bin ./scripts/install-golangci-lint.sh

USER gleam
ENV GOPATH=/home/gleam/go GOWORK=off GOTOOLCHAIN=local GOFLAGS=-buildvcs=false
ENV PATH="${GOPATH}/bin:${PATH}"
COPY --chown=gleam:gleam go.mod go.sum ./
RUN go mod download \
    && go build net/http/httptest net/http/httputil testing github.com/go-redis/redis/v8

COPY --chown=gleam:gleam . .
CMD ["./scripts/test-dev.sh"]
