#!/usr/bin/env python3
"""Replay origin-down checks against a killed origin process."""

import importlib.util
import os
import signal
import time
from pathlib import Path

SCRATCH = Path(os.environ["ET_SCRATCH"])
spec = importlib.util.spec_from_file_location("journeys", SCRATCH / "journeys.py")
j = importlib.util.module_from_spec(spec)
spec.loader.exec_module(j)


def header(headers, name):
    for key, value in headers.items():
        if key.lower() == name.lower():
            return value
    return None


def main():
    rep = j.Report("replay-outage")
    origin_port = j.free_port()
    origin = j.start_proc(
        "replay-origin-proc",
        ["python3", str(SCRATCH / "origin_proc.py"), str(SCRATCH), os.environ["ET_WT"], str(origin_port)],
        origin_port,
    )
    gleam, gport = j.start_gleam("replay-outage-gleam", f"http://127.0.0.1:{origin_port}", ttl="1")
    rep.log(f"origin pid={origin.pid} port={origin_port} gleam pid={gleam.pid} port={gport}")
    try:
        heuristic = j.http_req(gport, "GET", "/heuristic")
        short = j.http_req(gport, "GET", "/short")
        rep.log(f"stored heuristic age={header(heuristic['headers'], 'Age')} short={short['status']}")
        time.sleep(3.2)
        os.kill(origin.pid, signal.SIGKILL)
        origin.popen.wait(timeout=3)
        closed = False
        for _ in range(30):
            if j.port_closed(origin_port):
                closed = True
                break
            time.sleep(0.05)
        direct = j.http_req(origin_port, "GET", "/heuristic", timeout=1)
        rep.check("killed origin refuses new connections", closed and direct["error"] is not None, direct)
        fresh = j.http_req(gport, "GET", "/heuristic", timeout=4)
        nocache = j.http_req(gport, "GET", "/heuristic", headers={"Cache-Control": "no-cache"}, timeout=4)
        expired = j.http_req(gport, "GET", "/short", timeout=4)
        only = j.http_req(gport, "GET", "/heuristic", headers={"Cache-Control": "only-if-cached"}, timeout=4)
        rep.dump({"fresh": fresh, "nocache": nocache, "expired": expired, "only": only})
        rep.log("gleam log tail:\n" + (j.LOGS / "replay-outage-gleam.log").read_text()[-1500:])
        rep.check(
            "fresh hit survives a killed origin",
            fresh["status"] == 200 and fresh["body"] == "heuristic-body" and header(fresh["headers"], "Age") is not None,
            fresh,
        )
        rep.check(
            "no-cache fails when the origin process is dead",
            nocache["status"] in (502, 504) and nocache["elapsed"] < 3,
            nocache,
        )
        rep.check(
            "max-age expiry fails closed when the origin process is dead",
            expired["status"] in (502, 504) and expired["elapsed"] < 3 and expired["body"] != "short-fresh",
            expired,
        )
        rep.check(
            "only-if-cached still serves the fresh entry",
            only["status"] == 200 and only["body"] == "heuristic-body",
            only,
        )
    finally:
        j.stop_all()
        rep.save()


if __name__ == "__main__":
    main()
