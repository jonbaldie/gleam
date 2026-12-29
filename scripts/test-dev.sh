#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."
go build ./...
golangci-lint run --build-tags=gms_pure_go ./...
python3 -m unittest discover -s scripts/tests -v
python3 -m unittest discover -s .claude/skills/resume-from-pr/tests -v

redis_dir=$(mktemp -d)
redis-server --bind 127.0.0.1 --dir "$redis_dir" --save '' --appendonly no --loglevel warning &
redis_pid=$!
trap 'kill "$redis_pid" 2>/dev/null || true; wait "$redis_pid" || true; rmdir "$redis_dir"' EXIT

for attempt in {1..50}; do
    if [[ $(timeout 1 redis-cli ping 2>/dev/null) == PONG ]] &&
        timeout 1 redis-cli info server | grep -q "^process_id:${redis_pid}[[:space:]]*$"; then
        break
    fi
    if ! kill -0 "$redis_pid" 2>/dev/null || (( attempt == 50 )); then
        echo 'Test Redis failed to start on 127.0.0.1:6379' >&2
        exit 1
    fi
    sleep 0.1
done

TMPDIR=/tmp bash scripts/test-module-consumer.sh &
consumer_pid=$!
test_status=0
GLEAM_TEST_REDIS_URL=redis://127.0.0.1:6379/0 go test -count=1 ./... || test_status=$?
wait "$consumer_pid"
exit "$test_status"
