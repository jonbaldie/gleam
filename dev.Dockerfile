FROM golang:1.25.13-alpine

RUN apk add --no-cache bash curl gcc git musl-dev python3 \
    && adduser -D -s /bin/bash gleam \
    && install -d -o gleam -g gleam /workspace

COPY --from=redis:7-alpine /usr/local/bin/redis-server /usr/local/bin/redis-cli /usr/local/bin/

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
