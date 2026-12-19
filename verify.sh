#!/bin/bash
set -eu
img=gh1219:final
docker run --rm --network none "$img" bash -ec '
    test "$(id -u)" -ne 0
    test -w /workspace
    id -un
    go version
    golangci-lint version
    redis-server --version
    gcc --version | head -1
    git --version
    test "$(go env CGO_ENABLED)" = 1
    GOFLAGS="-buildvcs=false -v" ./scripts/test-dev.sh
    ! redis-cli ping 2>/dev/null
' >offline.log 2>&1 || { tail -20 offline.log; exit 1; }
head -6 offline.log
grep -E '^--- PASS: TestRedis|^ok[[:space:]]|issues\.|^external consumer:' offline.log
test "$(grep -c '^--- PASS: TestRedis' offline.log)" = 8
! grep -q -- '--- SKIP' offline.log || exit 1
docker run --rm --network none -v "$PWD/final:/workspace:ro" "$img" >mounted.log 2>&1 || { tail -20 mounted.log; exit 1; }
grep 'external consumer' mounted.log
echo 'Read-only repository mount passed'
docker run --rm --network none "$img" bash -ec '
    printf "package cache\nimport \"testing\"\nfunc TestIntentionalFailure(t *testing.T) { t.Fatal(\"gate probe\") }\n" >> cache/gate_probe_test.go
    if ./scripts/test-dev.sh > /tmp/out 2>&1; then exit 1; fi
    grep "FAIL: TestIntentionalFailure" /tmp/out
    grep "external consumer:" /tmp/out
    rm cache/gate_probe_test.go
    sed -i "s/if calls != 1/if calls != 2/" scripts/test-module-consumer.sh
    if ./scripts/test-dev.sh > /tmp/out 2>&1; then exit 1; fi
    grep "panic: origin calls" /tmp/out
    if redis-cli ping 2>/dev/null; then exit 1; fi
    echo "Both failure paths returned nonzero and Redis stopped"
'
docker run --rm --network none "$img" bash -ec 'GOFLAGS="-buildvcs=false -race" ./scripts/test-dev.sh' >race.log 2>&1 || { tail -20 race.log; exit 1; }
cat race.log
