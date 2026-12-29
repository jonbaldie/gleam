FROM golang:1.26.12-alpine@sha256:4d2cf55d41880773be5cf6ad35fbdd53d3555d44e476a7892594482eac973bbe

RUN apk add --no-cache bash curl gcc git jq musl-dev python3 \
    && adduser -D -s /bin/bash gleam \
    && install -d -o gleam -g gleam /workspace

COPY --from=redis:7-alpine@sha256:7f7d30b7fdd09467bac58198a1f166dd69789d348d4fe859cccb20e0cf287fbe /usr/local/bin/redis-server /usr/local/bin/redis-cli /usr/local/bin/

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
