#!/usr/bin/env python3
import importlib.util
import os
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
    rep = j.Report("probe-extra")
    state = j.State()
    server, origin_port, thread = j.start_origin(state)
    try:
        gleam, gport = j.start_gleam(
            "probe-vary",
            f"http://127.0.0.1:{origin_port}",
            vary="Accept-Language",
        )
        en = j.http_req(gport, "GET", "/vary", headers={"Accept-Language": "en"})
        fr = j.http_req(gport, "GET", "/vary", headers={"Accept-Language": "fr"})
        en2 = j.http_req(gport, "GET", "/vary", headers={"Accept-Language": "en"})
        fr2 = j.http_req(gport, "GET", "/vary", headers={"Accept-Language": "fr"})
        count = j.counts(origin_port).get("GET /vary")
        rep.dump({"en": en, "fr": fr, "en2": en2, "fr2": fr2, "count": count})
        rep.check(
            "configured Accept-Language keeps separate representations",
            en["body"] == "lang=en" and fr["body"] == "lang=fr" and en2["body"] == "lang=en" and fr2["body"] == "lang=fr"
            and count == 2 and header(en2["headers"], "Age") is not None,
            f"count={count} en2={en2['body']!r} fr2={fr2['body']!r}",
        )
        gleam.stop()

        gleam, gport = j.start_gleam("probe-head", f"http://127.0.0.1:{origin_port}")
        head = j.http_req(gport, "HEAD", "/page")
        get = j.http_req(gport, "GET", "/page")
        head2 = j.http_req(gport, "HEAD", "/page")
        get2 = j.http_req(gport, "GET", "/page")
        counts = j.counts(origin_port)
        rep.dump({"head": head, "get": get, "head2": head2, "get2": get2, "counts": counts})
        rep.check(
            "head before get does not empty the get body",
            head["status"] == 200 and head["body_len"] == 0 and get["status"] == 200
            and get["body"].startswith("page-v") and get2["body"] == get["body"]
            and head2["body_len"] == 0 and counts.get("GET /page") == 1,
            f"get={get['body']!r} get2={get2['body']!r} counts={counts}",
        )
    finally:
        j.stop_origin(server, thread)
        j.stop_all()

    # Documented default origin, best-effort. A network failure is not a product failure.
    rep2 = j.Report("probe-https")
    try:
        gleam, gport = j.start_gleam("probe-https", "https://example.com")
        page = j.http_req(gport, "GET", "/", timeout=8)
        page2 = j.http_req(gport, "GET", "/", timeout=8)
        rep2.dump({"page": {k: page[k] for k in ("status", "body_len", "elapsed", "error", "headers")}, "page2_status": page2["status"], "page2_len": page2["body_len"], "page2_age": header(page2["headers"], "Age")})
        rep2.check(
            "https example.com front door returns a page twice",
            page["status"] == 200 and page["body_len"] > 0 and page2["status"] == 200 and page2["body_len"] == page["body_len"],
            f"status={page['status']} len={page['body_len']} err={page['error']} second={page2['status']} age={header(page2['headers'], 'Age')}",
        )
    except Exception as exc:
        rep2.log(f"BLOCKED https probe: {exc}")
        rep2.check("https example.com front door returns a page twice", False, str(exc))
    finally:
        j.stop_all()
        rep.save()
        rep2.save()


if __name__ == "__main__":
    main()
