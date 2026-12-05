#!/usr/bin/env python3
"""Replay the checks the first run did not observe reliably."""

import importlib.util
import os
import time
from pathlib import Path

SCRATCH = Path(os.environ["ET_SCRATCH"])
spec = importlib.util.spec_from_file_location("journeys", SCRATCH / "journeys.py")
j = importlib.util.module_from_spec(spec)
spec.loader.exec_module(j)

EVIDENCE = j.EVIDENCE


def beat_atomic():
    path = j.HB
    tmp = path.with_suffix(".tmp")
    tmp.write_text(str(time.time()))
    tmp.replace(path)


j.beat = beat_atomic


def header(headers, name):
    for key, value in headers.items():
        if key.lower() == name.lower():
            return value
    return None


def alive(pid):
    try:
        os.kill(pid, 0)
        return True
    except OSError:
        return False


def replay_failed_post():
    rep = j.Report("replay-failed-post")
    state = j.State()
    server, origin_port, thread = j.start_origin(state)
    try:
        gleam, gport = j.start_gleam("replay-post", f"http://127.0.0.1:{origin_port}")
        first = j.http_req(gport, "GET", "/page")
        second = j.http_req(gport, "GET", "/page")
        before = j.counts(origin_port).get("GET /page")
        state.fail_post = True
        failed = j.http_req(gport, "POST", "/page", body=b"nope")
        still = j.http_req(gport, "GET", "/page")
        after = j.counts(origin_port).get("GET /page")
        rep.dump({"first": first, "second": second, "failed": failed, "still": still, "before": before, "after": after})
        rep.check(
            "failed post leaves the cached get in place",
            failed["status"] == 500 and still["body"] == second["body"] == first["body"] and after == before == 1
            and header(still["headers"], "Age") is not None,
            f"status={failed['status']} before={before} after={after} still={still['body']!r} age={header(still['headers'], 'Age')}",
        )
    finally:
        j.stop_origin(server, thread)
        j.stop_all()
    return rep.save(), rep.checks


def replay_conditional():
    rep = j.Report("replay-conditional")
    state = j.State()
    server, origin_port, thread = j.start_origin(state)
    redis, rport = j.start_redis()
    try:
        gleam, gport = j.start_gleam(
            "replay-cond",
            f"http://127.0.0.1:{origin_port}",
            cache="redis",
            redis_url=f"redis://127.0.0.1:{rport}/0",
        )
        first = j.http_req(gport, "GET", "/page", host="assets.example")
        etag = header(first["headers"], "ETag")
        rep.log(f"etag={etag!r} headers={first['headers']}")
        pair = j.persistent(gport, [
            ("GET", "/page", {"If-None-Match": etag}, None),
            ("GET", "/page", {}, None),
        ], host="assets.example")
        count = j.counts(origin_port).get("GET /page")
        rep.dump({"first": first, "pair": pair, "count": count})
        cond = pair[0]
        follow = pair[1] if len(pair) > 1 else {"error": "missing"}
        rep.check(
            "redis if-none-match 304 then full get on the same connection",
            cond.get("status") == 304 and cond.get("body_len") == 0 and not cond.get("error")
            and header(cond.get("headers", {}), "ETag") == etag
            and header(cond.get("headers", {}), "Content-Length") in (None, "0")
            and follow.get("status") == 200 and follow.get("body") == first["body"] and not follow.get("error")
            and count == 1,
            f"cond={cond} follow={follow} count={count}",
        )
    finally:
        j.stop_origin(server, thread)
        j.stop_all()
    return rep.save(), rep.checks


def replay_origin_down_and_ttl():
    rep = j.Report("replay-freshness")
    state = j.State()
    server, origin_port, thread = j.start_origin(state)
    try:
        gleam, gport = j.start_gleam("replay-fresh", f"http://127.0.0.1:{origin_port}", ttl="1")
        rep.log(f"gleam pid={gleam.pid} port={gport} origin={origin_port}")
        heuristic = j.http_req(gport, "GET", "/heuristic")
        short = j.http_req(gport, "GET", "/short")
        # Prove no-cache reaches origin while it is up.
        forced_up = j.http_req(gport, "GET", "/heuristic", headers={"Cache-Control": "no-cache"})
        up_count = j.counts(origin_port).get("GET /heuristic")
        rep.check(
            "no-cache reaches origin while it is up",
            up_count == 2 and header(forced_up["headers"], "Age") is None and forced_up["body"] == "heuristic-body",
            f"count={up_count} age={header(forced_up['headers'], 'Age')}",
        )
        time.sleep(3.2)
        j.stop_origin(server, thread)
        closed = False
        for _ in range(20):
            if j.port_closed(origin_port):
                closed = True
                break
            time.sleep(0.1)
        rep.check("origin port is closed before the outage requests", closed, origin_port)
        fresh = j.http_req(gport, "GET", "/heuristic", timeout=4)
        nocache = j.http_req(gport, "GET", "/heuristic", headers={"Cache-Control": "no-cache"}, timeout=4)
        expired = j.http_req(gport, "GET", "/short", timeout=4)
        only = j.http_req(gport, "GET", "/heuristic", headers={"Cache-Control": "only-if-cached"}, timeout=4)
        rep.dump({"fresh": fresh, "nocache": nocache, "expired": expired, "only": only, "short_age_at_store": header(short["headers"], "Age")})
        rep.check(
            "fresh heuristic hit succeeds with origin down",
            fresh["status"] == 200 and fresh["body"] == "heuristic-body" and header(fresh["headers"], "Age") is not None
            and fresh["elapsed"] < 2,
            fresh,
        )
        rep.check(
            "no-cache does not serve the fresh entry when origin is down",
            nocache["status"] in (502, 504) and nocache["body"] != "heuristic-body" and nocache["elapsed"] < 3,
            nocache,
        )
        rep.check(
            "entry past max-age is not served and does not hang when origin is down",
            expired["status"] in (502, 504) and expired["elapsed"] < 3 and expired["body"] != "short-fresh",
            expired,
        )
        rep.check(
            "only-if-cached serves the fresh entry without origin",
            only["status"] == 200 and only["body"] == "heuristic-body",
            only,
        )

        # New origin and gleam for the one-minute heuristic lifetime.
        gleam.stop()
        server, origin_port, thread = j.start_origin(state)
        gleam, gport = j.start_gleam("replay-ttl", f"http://127.0.0.1:{origin_port}", ttl="1")
        before = j.counts(origin_port).get("GET /heuristic", 0)
        once = j.http_req(gport, "GET", "/heuristic")
        start = time.time()
        died = None
        while time.time() - start < 65:
            beat_atomic()
            if gleam.popen.poll() is not None:
                died = gleam.popen.returncode
                break
            time.sleep(1)
        waited = round(time.time() - start, 1)
        rep.log(f"ttl wait {waited}s gleam_exit={died} alive={alive(gleam.pid)}")
        after = j.http_req(gport, "GET", "/heuristic")
        delta = j.counts(origin_port).get("GET /heuristic", 0) - before
        rep.dump({"once": once, "after": after, "delta": delta, "waited": waited, "gleam_exit": died})
        rep.check(
            "gleam stays up for the ttl wait",
            died is None and alive(gleam.pid),
            f"exit={died}",
        )
        rep.check(
            "heuristic entry is fetched again after one minute",
            once["status"] == 200 and after["status"] == 200 and after["body"] == "heuristic-body" and delta == 2
            and header(after["headers"], "Age") is None,
            f"delta={delta} waited={waited} after_age={header(after['headers'], 'Age')} after_status={after['status']}",
        )
    finally:
        try:
            j.stop_origin(server, thread)
        except Exception:
            pass
        j.stop_all()
    return rep.save(), rep.checks


def replay_legacy_age():
    rep = j.Report("replay-legacy-age")
    state = j.State()
    server, origin_port, thread = j.start_origin(state)
    redis, rport = j.start_redis()
    url = f"redis://127.0.0.1:{rport}/0"
    try:
        old, old_port = j.start_gleam(
            "replay-old", f"http://127.0.0.1:{origin_port}", cache="redis", redis_url=url, binary=j.GLEAM_OLD,
        )
        first = j.http_req(old_port, "GET", "/legacy", host="assets.example")
        time.sleep(3.2)
        old.stop()
        new, new_port = j.start_gleam(
            "replay-new", f"http://127.0.0.1:{origin_port}", cache="redis", redis_url=url,
        )
        upgraded = j.http_req(new_port, "GET", "/legacy", host="assets.example")
        count = j.counts(origin_port).get("GET /legacy")
        age = header(upgraded["headers"], "Age")
        rep.dump({"first": first, "upgraded": upgraded, "count": count, "age": age})
        rep.check(
            "v0.3.1 still serves the three-second-old v0.3.0 entry",
            upgraded["body"] == "legacy-body" and count == 1,
            f"count={count} body={upgraded['body']!r}",
        )
        rep.log(f"OBSERVE legacy age after 3s residence: {age}")
        rep.check(
            "legacy entry age includes residence time",
            age is not None and int(age) >= 2,
            f"Age={age} after about 3 seconds between store and read",
        )
    finally:
        j.stop_origin(server, thread)
        j.stop_all()
    return rep.save(), rep.checks


def main():
    beat_atomic()
    results = {}
    try:
        results["post"] = replay_failed_post()[1]
        results["conditional"] = replay_conditional()[1]
        results["legacy"] = replay_legacy_age()[1]
        results["freshness"] = replay_origin_down_and_ttl()[1]
    finally:
        j.stop_all()
        (EVIDENCE / "replay-summary.json").write_text(__import__("json").dumps(results, indent=2))
        failed = [f"{k}: {c['name']}" for k, checks in results.items() for c in checks if not c["ok"]]
        print("REPLAY FAILED:")
        for item in failed:
            print(" -", item)
        print(f"replay_failed_count={len(failed)}")


if __name__ == "__main__":
    main()
