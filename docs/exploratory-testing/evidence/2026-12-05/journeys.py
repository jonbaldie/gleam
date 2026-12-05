#!/usr/bin/env python3
"""Drive Gleam through its HTTP interface. Records observations; does not fix the product."""

import http.client
import json
import os
import socket
import subprocess
import threading
import time
import traceback
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import parse_qs, urlparse

SCRATCH = Path(os.environ["ET_SCRATCH"])
WT = Path(os.environ["ET_WT"])
GLEAM = WT / ".et-bin" / "gleam"
GLEAM_OLD = WT / ".et-bin" / "gleam-v0.3.0"
EVIDENCE = SCRATCH / "evidence"
LOGS = SCRATCH / "logs"
REG = SCRATCH / "resources.tsv"
HB = SCRATCH / "heartbeat"

EVIDENCE.mkdir(exist_ok=True)
LOGS.mkdir(exist_ok=True)


def beat():
    HB.write_text(str(time.time()))


def register(kind, ident, port, desc):
    with REG.open("a") as f:
        f.write(f"{kind}\t{ident}\t{port}\t{desc}\n")


def free_port():
    s = socket.socket()
    s.bind(("127.0.0.1", 0))
    port = s.getsockname()[1]
    s.close()
    return port


def wait_port(port, timeout=5):
    deadline = time.time() + timeout
    while time.time() < deadline:
        beat()
        try:
            with socket.create_connection(("127.0.0.1", port), 0.2):
                return True
        except OSError:
            time.sleep(0.05)
    return False


def port_closed(port):
    try:
        with socket.create_connection(("127.0.0.1", port), 0.3):
            return False
    except OSError:
        return True


class State:
    def __init__(self):
        self.lock = threading.Lock()
        self.counts = {}
        self.page_version = 1
        self.fail_post = False
        self.notes = []

    def hit(self, method, path):
        key = f"{method} {path}"
        with self.lock:
            self.counts[key] = self.counts.get(key, 0) + 1
            return self.counts[key]

    def count(self, method, path):
        with self.lock:
            return self.counts.get(f"{method} {path}", 0)

    def snapshot(self):
        with self.lock:
            return dict(self.counts)


STATE = State()


class Origin(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, fmt, *args):
        return

    def _read_body(self):
        n = int(self.headers.get("Content-Length", "0") or 0)
        return self.rfile.read(n) if n else b""

    def _send(self, status, body=b"", headers=None, chunked_trailers=None):
        headers = headers or []
        self.send_response(status)
        if chunked_trailers is None:
            self.send_header("Content-Length", str(len(body)))
        else:
            self.send_header("Transfer-Encoding", "chunked")
        for k, v in headers:
            self.send_header(k, v)
        self.end_headers()
        if chunked_trailers is not None:
            self.wfile.write(b"%x\r\n%b\r\n" % (len(body), body))
            trailer = "".join(f"{k}: {v}\r\n" for k, v in chunked_trailers)
            self.wfile.write(b"0\r\n" + trailer.encode() + b"\r\n")
        elif body and self.command != "HEAD":
            self.wfile.write(body)
        self.wfile.flush()

    def _page_headers(self, version):
        return [
            ("Cache-Control", "public, max-age=300"),
            ("ETag", f'"v{version}"'),
            ("Last-Modified", "Fri, 01 Dec 2026 00:00:00 GMT"),
            ("X-Marker", "page"),
        ]

    def do_HEAD(self):
        self.do_GET()

    def do_GET(self):
        parsed = urlparse(self.path)
        path, qs = parsed.path, parsed.query
        n = self.server.state.hit(self.command, self.path)
        host = self.headers.get("Host", "")
        if path == "/__counts":
            with self.server.state.lock:
                payload = json.dumps(self.server.state.counts).encode()
            self._send(200, payload, [("Cache-Control", "no-store"), ("Content-Type", "application/json")])
            return
        if path == "/page":
            version = self.server.state.page_version
            body = f"page-v{version} q={qs}".encode()
            self._send(200, body, self._page_headers(version))
            return
        if path == "/heuristic":
            self._send(200, b"heuristic-body", [("X-Marker", "heuristic")])
            return
        if path == "/short":
            self._send(200, b"short-fresh", [("Cache-Control", "public, max-age=2"), ("ETag", '"short"')])
            return
        if path == "/range-file":
            body = b"0123456789"
            rng = self.headers.get("Range")
            if rng == "bytes=0-3":
                self._send(206, body[:4], [
                    ("Cache-Control", "public, max-age=60"),
                    ("Content-Range", "bytes 0-3/10"),
                    ("ETag", '"range"'),
                ])
                return
            self._send(200, body, [("Cache-Control", "public, max-age=60"), ("ETag", '"range"'), ("Accept-Ranges", "bytes")])
            return
        if path == "/set-cookie":
            self._send(200, b"cookie-page", [
                ("Cache-Control", "public, max-age=60"),
                ("Set-Cookie", "session=secret"),
            ])
            return
        if path == "/vary-lang":
            lang = self.headers.get("Accept-Language", "none")
            body = f"lang={lang}".encode()
            self._send(200, body, [
                ("Cache-Control", "public, max-age=60"),
                ("Vary", "Accept-Language"),
                ("ETag", f'"lang-{lang}"'),
            ])
            return
        if path == "/echo":
            body = json.dumps({
                "host": host,
                "path": self.path,
                "x_request_id": self.headers.get("X-Request-Id"),
                "cookie": self.headers.get("Cookie"),
                "count": n,
            }).encode()
            self._send(200, body, [("Cache-Control", "no-store"), ("Content-Type", "application/json")])
            return
        if path == "/trailers":
            self._send(200, b"hello-trailers", [
                ("Cache-Control", "public, max-age=60"),
                ("Trailer", "X-Checksum"),
                ("ETag", '"trailers"'),
            ], chunked_trailers=[("X-Checksum", "abc")])
            return
        if path == "/bare-max-age":
            self._send(200, b"bare", [("Cache-Control", "max-age"), ("ETag", '"bare"')])
            return
        if path == "/multi-expires":
            self._send(200, b"expires", [
                ("Expires", "Fri, 01 Dec 2030 00:00:00 GMT"),
                ("Expires", "Fri, 01 Dec 2030 00:00:00 GMT"),
                ("ETag", '"exp"'),
            ])
            return
        if path == "/multi-lm":
            self._send(200, b"multi-lm", [
                ("Cache-Control", "public, max-age=60"),
                ("Last-Modified", "Sat, 01 Dec 2026 01:00:00 GMT"),
                ("Last-Modified", "Sat, 01 Dec 2026 03:00:00 GMT"),
                ("ETag", '"mlm"'),
            ])
            return
        if path == "/redirect":
            self._send(302, b"", [("Location", "/page"), ("Cache-Control", "public, max-age=60")])
            return
        if path == "/missing":
            self._send(404, b"missing", [("Cache-Control", "public, max-age=60")])
            return
        if path == "/legacy":
            self._send(200, b"legacy-body", [("Cache-Control", "public, max-age=120"), ("ETag", '"legacy"')])
            return
        if path == "/newpath":
            self._send(200, b"newpath-body", [("Cache-Control", "public, max-age=120"), ("ETag", '"newpath"')])
            return
        self._send(404, b"no-such-path")

    def do_POST(self):
        body = self._read_body()
        self.server.state.hit("POST", self.path)
        if self.path.split("?")[0] == "/page":
            if self.server.state.fail_post:
                self._send(500, b"nope")
                return
            text = body.decode() or "from-post"
            with self.server.state.lock:
                self.server.state.page_version += 1
                version = self.server.state.page_version
                self.server.state.notes.append(text)
            self._send(204, b"", [("X-Stored", text), ("X-Version", str(version))])
            return
        self._send(204, b"")

    def do_DELETE(self):
        self.server.state.hit("DELETE", self.path)
        if self.path.split("?")[0] == "/page":
            with self.server.state.lock:
                self.server.state.page_version += 1
            self._send(204, b"")
            return
        self._send(204, b"")

    def do_PATCH(self):
        body = self._read_body()
        self.server.state.hit("PATCH", self.path)
        with self.server.state.lock:
            self.server.state.page_version += 1
            self.server.state.notes.append("patch:" + body.decode())
        self._send(200, b"patched", [("Cache-Control", "no-store")])


class OriginServer(ThreadingHTTPServer):
    def __init__(self, addr, state):
        self.state = state
        super().__init__(addr, Origin)


class Proc:
    def __init__(self, name, popen, port):
        self.name = name
        self.popen = popen
        self.port = port
        self.log_path = LOGS / f"{name}.log"

    @property
    def pid(self):
        return self.popen.pid

    def stop(self):
        if self.popen.poll() is None:
            self.popen.terminate()
            try:
                self.popen.wait(timeout=3)
            except subprocess.TimeoutExpired:
                self.popen.kill()
                self.popen.wait(timeout=3)


PROCS = []


def start_proc(name, cmd, port, env=None, wait=True):
    logf = open(LOGS / f"{name}.log", "w")
    popen = subprocess.Popen(
        cmd,
        stdout=logf,
        stderr=subprocess.STDOUT,
        env=env,
        start_new_session=True,
    )
    register("process", str(popen.pid), str(port or ""), name)
    proc = Proc(name, popen, port)
    PROCS.append(proc)
    if wait and port:
        if not wait_port(port):
            raise RuntimeError(f"{name} did not listen on {port}; log={proc.log_path.read_text()[-500:]}")
    beat()
    return proc


def start_origin(state):
    port = free_port()
    server = OriginServer(("127.0.0.1", port), state)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    register("thread", f"origin-{port}", str(port), "python-origin")
    if not wait_port(port):
        raise RuntimeError("origin failed")
    return server, port, thread


def stop_origin(server, thread):
    server.shutdown()
    server.server_close()
    thread.join(timeout=3)


def start_redis():
    port = free_port()
    data = SCRATCH / f"redis-{port}"
    data.mkdir()
    proc = start_proc(
        f"redis-{port}",
        [
            "redis-server",
            "--bind", "127.0.0.1",
            "--port", str(port),
            "--save", "",
            "--appendonly", "no",
            "--dir", str(data),
            "--daemonize", "no",
            "--protected-mode", "yes",
            "--loglevel", "warning",
        ],
        port,
    )
    return proc, port


def gleam_env(origin, port, **extra):
    env = os.environ.copy()
    env.update({
        "ORIGIN_URL": origin,
        "PORT": str(port),
        "TTL_MINUTES": extra.pop("TTL_MINUTES", "5"),
        "CACHE_TYPE": extra.pop("CACHE_TYPE", "memory"),
    })
    env.pop("REDIS_URL", None)
    for k, v in extra.items():
        if v is None:
            env.pop(k, None)
        else:
            env[k] = v
    return env


def start_gleam(name, origin, cache="memory", ttl="5", redis_url=None, vary=None, binary=None):
    port = free_port()
    extra = {"TTL_MINUTES": ttl, "CACHE_TYPE": cache}
    if redis_url:
        extra["REDIS_URL"] = redis_url
    if vary is not None:
        extra["CACHE_VARY_HEADERS"] = vary
    env = gleam_env(origin, port, **extra)
    proc = start_proc(name, [str(binary or GLEAM)], port, env=env)
    return proc, port


def http_req(port, method, path, headers=None, body=None, timeout=5, host=None):
    headers = dict(headers or {})
    if host:
        headers["Host"] = host
    t0 = time.time()
    conn = http.client.HTTPConnection("127.0.0.1", port, timeout=timeout)
    try:
        conn.request(method, path, body=body, headers=headers)
        resp = conn.getresponse()
        payload = resp.read()
        elapsed = time.time() - t0
        return {
            "status": resp.status,
            "headers": dict(resp.getheaders()),
            "body": payload.decode("utf-8", "replace"),
            "body_len": len(payload),
            "elapsed": round(elapsed, 3),
            "error": None,
        }
    except Exception as e:
        return {
            "status": None,
            "headers": {},
            "body": "",
            "body_len": 0,
            "elapsed": round(time.time() - t0, 3),
            "error": repr(e),
        }
    finally:
        conn.close()


def persistent(port, requests, timeout=4, host=None):
    conn = http.client.HTTPConnection("127.0.0.1", port, timeout=timeout)
    out = []
    try:
        for method, path, headers, body in requests:
            headers = dict(headers or {})
            if host:
                headers["Host"] = host
            t0 = time.time()
            try:
                conn.request(method, path, body=body, headers=headers)
                resp = conn.getresponse()
                payload = resp.read()
                out.append({
                    "status": resp.status,
                    "headers": dict(resp.getheaders()),
                    "body": payload.decode("utf-8", "replace"),
                    "body_len": len(payload),
                    "elapsed": round(time.time() - t0, 3),
                    "error": None,
                })
            except Exception as e:
                out.append({
                    "status": None,
                    "headers": {},
                    "body": "",
                    "body_len": 0,
                    "elapsed": round(time.time() - t0, 3),
                    "error": repr(e),
                })
                break
    finally:
        conn.close()
    return out


def raw_request(port, request, timeout=4):
    s = socket.create_connection(("127.0.0.1", port), timeout)
    s.settimeout(timeout)
    s.sendall(request)
    data = b""
    while True:
        try:
            chunk = s.recv(65536)
        except socket.timeout:
            break
        if not chunk:
            break
        data += chunk
    s.close()
    return data


def counts(origin_port):
    res = http_req(origin_port, "GET", "/__counts")
    if res["error"]:
        return {"error": res["error"]}
    return json.loads(res["body"])


def run_sync(cmd, env, timeout=3):
    try:
        p = subprocess.run(cmd, env=env, capture_output=True, text=True, timeout=timeout)
        return p.returncode, p.stdout + p.stderr
    except subprocess.TimeoutExpired as e:
        return "timeout", (e.stdout or "") + (e.stderr or "")


class Report:
    def __init__(self, name):
        self.name = name
        self.lines = []
        self.checks = []

    def log(self, msg):
        self.lines.append(msg)
        print(f"[{self.name}] {msg}", flush=True)

    def check(self, name, ok, detail):
        self.checks.append({"name": name, "ok": bool(ok), "detail": detail})
        self.log(f"{'OK' if ok else 'FAIL'} {name}: {detail}")

    def dump(self, obj):
        self.lines.append(json.dumps(obj, indent=2, default=str))

    def save(self):
        path = EVIDENCE / f"{self.name}.txt"
        path.write_text("\n".join(self.lines) + "\n")
        (EVIDENCE / f"{self.name}.checks.json").write_text(json.dumps(self.checks, indent=2))
        return path


def stop_all():
    for proc in reversed(PROCS):
        proc.stop()
    PROCS.clear()


def journey_config_and_static():
    rep = Report("j1-static")
    state = State()
    # Correcting a bad CACHE_TYPE, then a bad origin, then a working start.
    env = os.environ.copy()
    env["CACHE_TYPE"] = "Redis"
    env["ORIGIN_URL"] = "http://127.0.0.1:9"
    env["PORT"] = "1"
    code, out = run_sync([str(GLEAM)], env)
    rep.log(f"bad CACHE_TYPE exit={code} output={out.strip()!r}")
    rep.check("bad cache type exits", code == 1 and "CACHE_TYPE" in out, out.strip())

    env["CACHE_TYPE"] = "memory"
    env["ORIGIN_URL"] = "not a url"
    code, out = run_sync([str(GLEAM)], env)
    rep.log(f"bad ORIGIN_URL exit={code} output={out.strip()!r}")
    rep.check("bad origin exits", code == 1 and "ORIGIN_URL" in out, out.strip())

    server, origin_port, thread = start_origin(state)
    try:
        gleam, gport = start_gleam("j1-gleam", f"http://127.0.0.1:{origin_port}")
        rep.log(f"origin={origin_port} gleam={gport} pid={gleam.pid}")
        started = (LOGS / "j1-gleam.log").read_text()
        rep.log(f"startup log: {started.strip()}")

        first = http_req(gport, "GET", "/page")
        second = http_req(gport, "GET", "/page")
        time.sleep(1.1)
        third = http_req(gport, "GET", "/page")
        c = counts(origin_port)
        rep.dump({"first": first, "second": second, "third": third, "counts": c})
        rep.check(
            "second get is cache hit",
            first["status"] == 200 and second["status"] == 200 and second["body"] == first["body"]
            and c.get("GET /page") == 1 and "Age" in second["headers"],
            f"counts={c.get('GET /page')} age2={second['headers'].get('Age')} age3={third['headers'].get('Age')}",
        )
        rep.check("age increases after a second", third["headers"].get("Age") not in (None, "0"), third["headers"].get("Age"))

        blue = http_req(gport, "GET", "/page?color=blue")
        blue2 = http_req(gport, "GET", "/page?color=blue")
        c = counts(origin_port)
        rep.check(
            "query strings are separate and repeated",
            blue["body"] != first["body"] and "color=blue" in blue["body"] and c.get("GET /page?color=blue") == 1,
            f"blue={blue['body']!r} count={c.get('GET /page?color=blue')}",
        )

        encoded = http_req(gport, "GET", "/page?name=a%20b")
        echo = http_req(origin_port, "GET", "/__counts")
        direct = http_req(origin_port, "GET", "/page?name=a%20b")
        # The direct call above incremented origin. Compare gleam-forwarded query via a no-store echo through gleam.
        echoed = http_req(gport, "GET", "/echo?name=a%20b", headers={"X-Request-Id": "rid-1"})
        rep.dump({"encoded": encoded, "echoed": echoed, "direct_page": direct})
        rep.check(
            "query and request id reach origin",
            echoed["status"] == 200 and "a%20b" in echoed["body"] and "rid-1" in echoed["body"],
            echoed["body"],
        )
        origin_host = json.loads(echoed["body"]).get("host")
        rep.check(
            "origin sees origin host not the gleam listen host",
            origin_host == f"127.0.0.1:{origin_port}",
            origin_host,
        )

        head = http_req(gport, "HEAD", "/page")
        after_head = http_req(gport, "GET", "/page")
        c = counts(origin_port)
        rep.dump({"head": head, "after_head": after_head, "counts": c})
        rep.check("head has no body", head["status"] == 200 and head["body_len"] == 0, head)
        rep.check(
            "head does not invalidate cached get",
            after_head["body"] == first["body"] and c.get("GET /page") == 1,
            f"get_count={c.get('GET /page')} head_count={c.get('HEAD /page')}",
        )

        full = http_req(gport, "GET", "/range-file")
        partial = http_req(gport, "GET", "/range-file", headers={"Range": "bytes=0-3"})
        full2 = http_req(gport, "GET", "/range-file")
        c = counts(origin_port)
        rep.dump({"full": full, "partial": partial, "full2": full2, "range_counts": c.get("GET /range-file")})
        rep.check(
            "range does not replace the full representation",
            full["body"] == "0123456789" and partial["status"] == 206 and partial["body"] == "0123"
            and full2["body"] == "0123456789" and c.get("GET /range-file") == 2,
            f"full2={full2['body']!r} count={c.get('GET /range-file')} partial_status={partial['status']}",
        )

        en = http_req(gport, "GET", "/vary-lang", headers={"Accept-Language": "en"})
        fr = http_req(gport, "GET", "/vary-lang", headers={"Accept-Language": "fr"})
        en2 = http_req(gport, "GET", "/vary-lang", headers={"Accept-Language": "en"})
        c = counts(origin_port)
        rep.dump({"en": en, "fr": fr, "en2": en2, "vary_count": c.get("GET /vary-lang")})
        rep.check(
            "unconfigured Vary is not cross-served",
            en["body"] == "lang=en" and fr["body"] == "lang=fr" and en2["body"] == "lang=en"
            and c.get("GET /vary-lang") == 3,
            f"count={c.get('GET /vary-lang')} en2={en2['body']!r}",
        )

        cookie = http_req(gport, "GET", "/set-cookie")
        cookie2 = http_req(gport, "GET", "/set-cookie")
        c = counts(origin_port)
        rep.dump({"cookie": cookie, "cookie2": cookie2, "cookie_count": c.get("GET /set-cookie")})
        def has_set_cookie(headers):
            return any(k.lower() == "set-cookie" for k in headers)

        rep.check(
            "set-cookie response is not reused",
            has_set_cookie(cookie["headers"]) and has_set_cookie(cookie2["headers"])
            and c.get("GET /set-cookie") == 2,
            f"count={c.get('GET /set-cookie')} first={cookie['headers']} second={cookie2['headers']}",
        )

        before = http_req(gport, "GET", "/page")
        posted = http_req(gport, "POST", "/page", body=b"hello-body", headers={"Content-Type": "text/plain"})
        after = http_req(gport, "GET", "/page")
        c = counts(origin_port)
        rep.dump({"before": before["body"], "posted": posted, "after": after["body"], "notes": state.notes, "get_count": c.get("GET /page")})
        rep.check(
            "post body is forwarded and invalidates",
            posted["status"] == 204 and posted["headers"].get("X-Stored") == "hello-body"
            and after["body"].startswith("page-v") and after["body"] != before["body"]
            and c.get("GET /page") == 2,
            f"stored={posted['headers'].get('X-Stored')} after={after['body']!r} gets={c.get('GET /page')}",
        )

        # Failed POST must not wipe the new representation.
        state.fail_post = True
        cached = http_req(gport, "GET", "/page")
        failed = http_req(gport, "POST", "/page", body=b"nope")
        still = http_req(gport, "GET", "/page")
        c = counts(origin_port)
        rep.dump({"failed": failed, "still": still["body"], "get_count": c.get("GET /page")})
        rep.check(
            "failed post does not invalidate",
            failed["status"] == 500 and still["body"] == cached["body"] and c.get("GET /page") == 3,
            f"status={failed['status']} still={still['body']!r} gets={c.get('GET /page')}",
        )
        state.fail_post = False

        qs = http_req(gport, "GET", "/page?keep=1")
        http_req(gport, "POST", "/page", body=b"other")
        qs2 = http_req(gport, "GET", "/page?keep=1")
        c = counts(origin_port)
        rep.check(
            "post does not invalidate a different query",
            qs["body"] == qs2["body"] and c.get("GET /page?keep=1") == 1,
            f"qs2={qs2['body']!r} count={c.get('GET /page?keep=1')}",
        )

        deleted = http_req(gport, "DELETE", "/page?keep=1")
        qs3 = http_req(gport, "GET", "/page?keep=1")
        c = counts(origin_port)
        rep.check(
            "delete invalidates that uri",
            deleted["status"] == 204 and c.get("GET /page?keep=1") == 2 and qs3["body"] != qs2["body"],
            f"qs3={qs3['body']!r} count={c.get('GET /page?keep=1')}",
        )

        missing = http_req(gport, "GET", "/missing")
        recovered = http_req(gport, "GET", "/page")
        rep.check(
            "a missing path can be corrected by requesting a real path",
            missing["status"] == 404 and recovered["status"] == 200 and recovered["body"].startswith("page-v"),
            f"missing={missing['status']} recovered={recovered['status']}",
        )

        redir = http_req(gport, "GET", "/redirect")
        redir2 = http_req(gport, "GET", "/redirect")
        c = counts(origin_port)
        rep.dump({"redir": redir, "redir2": redir2, "redirect_count": c.get("GET /redirect")})
        rep.check(
            "redirect is passed through and not stored",
            redir["status"] == 302 and redir["headers"].get("Location") == "/page" and c.get("GET /redirect") == 2,
            f"status={redir['status']} loc={redir['headers'].get('Location')} count={c.get('GET /redirect')}",
        )

        raw1 = raw_request(gport, b"GET /trailers HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n\r\n")
        raw2 = raw_request(gport, b"GET /trailers HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n\r\n")
        direct_raw = raw_request(origin_port, b"GET /trailers HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n\r\n")
        (EVIDENCE / "j1-trailers-direct.bin").write_bytes(direct_raw)
        (EVIDENCE / "j1-trailers-first.bin").write_bytes(raw1)
        (EVIDENCE / "j1-trailers-second.bin").write_bytes(raw2)
        rep.log(f"trailer direct has checksum={b'X-Checksum: abc' in direct_raw} first={b'X-Checksum: abc' in raw1} second={b'X-Checksum: abc' in raw2}")
        rep.check(
            "announced trailer survives a cache hit",
            b"X-Checksum: abc" in direct_raw and b"X-Checksum: abc" in raw1 and b"X-Checksum: abc" in raw2
            and b"hello-trailers" in raw2,
            f"direct={b'X-Checksum: abc' in direct_raw} first={b'X-Checksum: abc' in raw1} second={b'X-Checksum: abc' in raw2}",
        )

        forged = http_req(gport, "GET", "/ok%0Aforged-line")
        log_text = (LOGS / "j1-gleam.log").read_text()
        forged_lines = [line for line in log_text.splitlines() if "forged" in line or "ok%0A" in line or "ok\n" in line]
        rep.log("log lines mentioning forged/ok: " + repr(forged_lines))
        rep.log("--- gleam log tail ---")
        rep.log("\n".join(log_text.splitlines()[-15:]))
        rep.check(
            "encoded newline stays on one log line",
            forged["status"] == 404 and len(forged_lines) == 1 and "forged-line" in forged_lines[0] and "\n" not in forged_lines[0],
            forged_lines,
        )

        gleam.stop()
        # Empty vary: documented to ignore request headers, so two cookies share one stored body.
        state2 = state
        gleam2, gport2 = start_gleam(
            "j1-empty-vary",
            f"http://127.0.0.1:{origin_port}",
            vary="",
        )
        a = http_req(gport2, "GET", "/page?who=cookie", headers={"Cookie": "session=red"})
        b = http_req(gport2, "GET", "/page?who=cookie", headers={"Cookie": "session=blue"})
        c = counts(origin_port)
        rep.dump({"cookie_a": a["body"], "cookie_b": b["body"], "count": c.get("GET /page?who=cookie")})
        rep.check(
            "empty CACHE_VARY_HEADERS ignores cookies",
            a["status"] == 200 and b["body"] == a["body"] and c.get("GET /page?who=cookie") == 1,
            f"count={c.get('GET /page?who=cookie')} b={b['body']!r}",
        )
        gleam2.stop()
    finally:
        stop_origin(server, thread)
        stop_all()
    return rep.save(), rep.checks


def journey_redis():
    rep = Report("j2-redis")
    state = State()
    server, origin_port, thread = start_origin(state)
    redis, rport = start_redis()
    redis_url = f"redis://127.0.0.1:{rport}/0"
    host = "assets.example"
    try:
        bad_env = gleam_env(f"http://127.0.0.1:{origin_port}", free_port(), CACHE_TYPE="redis", REDIS_URL="not-a-url")
        code, out = run_sync([str(GLEAM)], bad_env)
        rep.log(f"bad redis url exit={code} output={out.strip()!r}")
        rep.check("bad redis url exits", code == 1 and "REDIS_URL" in out, out.strip())

        a, aport = start_gleam("j2-a", f"http://127.0.0.1:{origin_port}", cache="redis", redis_url=redis_url)
        b, bport = start_gleam("j2-b", f"http://127.0.0.1:{origin_port}", cache="redis", redis_url=redis_url)
        rep.log(f"redis={rport} A={aport} pid={a.pid} B={bport} pid={b.pid}")

        first = http_req(aport, "GET", "/page", host=host)
        second_b = http_req(bport, "GET", "/page", host=host)
        c = counts(origin_port)
        rep.dump({"first": first, "second_b": second_b, "count": c.get("GET /page")})
        rep.check(
            "second instance reuses the redis entry",
            first["status"] == 200 and second_b["body"] == first["body"] and c.get("GET /page") == 1
            and "Age" in second_b["headers"],
            f"count={c.get('GET /page')} age={second_b['headers'].get('Age')} body={second_b['body']!r}",
        )

        etag = first["headers"].get("ETag")
        pair = persistent(aport, [
            ("GET", "/page", {"If-None-Match": etag}, None),
            ("GET", "/page", {}, None),
        ], host=host)
        c = counts(origin_port)
        rep.dump({"conditional_pair": pair, "count": c.get("GET /page")})
        cond, follow = pair[0], pair[1] if len(pair) > 1 else {"error": "no second response"}
        rep.check(
            "conditional hit is an empty 304 and the next request on that connection still returns the body",
            cond.get("status") == 304 and cond.get("body_len") == 0 and not cond.get("error")
            and follow.get("status") == 200 and follow.get("body") == first["body"] and not follow.get("error")
            and c.get("GET /page") == 1,
            f"cond={cond} follow={follow} count={c.get('GET /page')}",
        )
        cl = cond.get("headers", {}).get("Content-Length")
        rep.check(
            "304 content-length is absent or zero",
            cl in (None, "0"),
            f"Content-Length={cl!r} etag={cond.get('headers', {}).get('ETag')!r} headers={cond.get('headers')}",
        )
        rep.check(
            "304 still carries the etag",
            cond.get("headers", {}).get("ETag") == etag,
            cond.get("headers", {}).get("ETag"),
        )

        mismatch = http_req(aport, "GET", "/page", headers={"If-None-Match": '"nope"', "If-Modified-Since": "Sat, 02 Dec 2026 00:00:00 GMT"}, host=host)
        c = counts(origin_port)
        rep.check(
            "if-none-match wins over a matching if-modified-since",
            mismatch["status"] == 200 and mismatch["body"] == first["body"] and c.get("GET /page") == 1,
            f"status={mismatch['status']} body={mismatch['body']!r} count={c.get('GET /page')}",
        )

        ims_hit = http_req(aport, "GET", "/page", headers={"If-Modified-Since": "Sat, 02 Dec 2026 00:00:00 GMT"}, host=host)
        ims_miss = http_req(aport, "GET", "/page", headers={"If-Modified-Since": "Thu, 01 Jan 2026 00:00:00 GMT"}, host=host)
        c = counts(origin_port)
        rep.dump({"ims_hit": ims_hit, "ims_miss": ims_miss})
        rep.check(
            "if-modified-since uses the stored last-modified",
            ims_hit["status"] == 304 and ims_hit["body_len"] == 0 and ims_miss["status"] == 200
            and ims_miss["body"] == first["body"] and c.get("GET /page") == 1,
            f"hit={ims_hit['status']} miss={ims_miss['status']} count={c.get('GET /page')}",
        )

        posted = http_req(bport, "POST", "/page", body=b"from-b", host=host)
        refreshed = http_req(aport, "GET", "/page", host=host)
        c = counts(origin_port)
        rep.check(
            "post through the other instance invalidates",
            posted["status"] == 204 and posted["headers"].get("X-Stored") == "from-b"
            and refreshed["body"] != first["body"] and c.get("GET /page") == 2,
            f"stored={posted['headers'].get('X-Stored')} body={refreshed['body']!r} count={c.get('GET /page')}",
        )

        a.stop()
        a2, aport2 = start_gleam("j2-a-restart", f"http://127.0.0.1:{origin_port}", cache="redis", redis_url=redis_url)
        restarted = http_req(aport2, "GET", "/page", host=host)
        c = counts(origin_port)
        rep.check(
            "restart still serves the redis entry",
            restarted["body"] == refreshed["body"] and c.get("GET /page") == 2 and "Age" in restarted["headers"],
            f"body={restarted['body']!r} age={restarted['headers'].get('Age')} count={c.get('GET /page')}",
        )

        # Multiple Last-Modified regression: IMS must not 304.
        warm = http_req(aport2, "GET", "/multi-lm", host=host)
        cond_lm = http_req(aport2, "GET", "/multi-lm", headers={"If-Modified-Since": "Sat, 01 Dec 2026 02:00:00 GMT"}, host=host)
        c = counts(origin_port)
        rep.dump({"warm": warm, "cond_lm": cond_lm, "count": c.get("GET /multi-lm")})
        rep.check(
            "multiple last-modified is not a 304",
            warm["status"] == 200 and cond_lm["status"] == 200 and cond_lm["body"] == "multi-lm",
            f"status={cond_lm['status']} body={cond_lm['body']!r} count={c.get('GET /multi-lm')}",
        )

        only_miss = http_req(aport2, "GET", "/no-such-cached", headers={"Cache-Control": "only-if-cached"}, host=host)
        c_before = counts(origin_port).get("GET /no-such-cached", 0)
        rep.check("only-if-cached miss is 504", only_miss["status"] == 504 and c_before == 0, only_miss)

        # Redis outage: a request still reaches origin, then caching resumes.
        redis.stop()
        during = http_req(aport2, "GET", "/page?during=outage", host=host, timeout=5)
        c = counts(origin_port)
        rep.dump({"during_outage": during, "count": c.get("GET /page?during=outage")})
        rep.check(
            "get during redis outage still reaches origin",
            during["status"] == 200 and during["body"].startswith("page-v") and c.get("GET /page?during=outage") == 1
            and during["elapsed"] < 8,
            f"status={during['status']} elapsed={during['elapsed']} body={during['body']!r}",
        )
        redis2, rport2 = start_redis()
        # The running gleam still points at the old redis port. Restart gleam against the new redis
        # only if the old port cannot come back. Bring the same redis back by starting on the same port
        # is not possible after stop if the port is free — start a new redis and a new gleam.
        redis_url2 = f"redis://127.0.0.1:{rport2}/0"
        a3, aport3 = start_gleam("j2-after-outage", f"http://127.0.0.1:{origin_port}", cache="redis", redis_url=redis_url2)
        miss = http_req(aport3, "GET", "/page", host=host)
        hit = http_req(aport3, "GET", "/page", host=host)
        c = counts(origin_port)
        rep.check(
            "caching resumes after redis returns",
            miss["status"] == 200 and hit["body"] == miss["body"] and c.get("GET /page") >= 3,
            f"hit_age={hit['headers'].get('Age')} page_count={c.get('GET /page')}",
        )

        # Upgrade and rollback. Fresh redis database.
        a.stop()
        a2.stop()
        a3.stop()
        b.stop()
        old, old_port = start_gleam(
            "j2-old",
            f"http://127.0.0.1:{origin_port}",
            cache="redis",
            redis_url=redis_url2,
            binary=GLEAM_OLD,
        )
        old_first = http_req(old_port, "GET", "/legacy", host=host)
        old_second = http_req(old_port, "GET", "/legacy", host=host)
        c = counts(origin_port)
        rep.check(
            "v0.3.0 caches before the upgrade",
            old_first["body"] == "legacy-body" and old_second["body"] == "legacy-body" and c.get("GET /legacy") == 1,
            f"count={c.get('GET /legacy')}",
        )
        old.stop()
        new, new_port = start_gleam(
            "j2-new",
            f"http://127.0.0.1:{origin_port}",
            cache="redis",
            redis_url=redis_url2,
        )
        upgraded = http_req(new_port, "GET", "/legacy", host=host)
        upgraded_cond = persistent(new_port, [
            ("GET", "/legacy", {"If-None-Match": '"legacy"'}, None),
            ("GET", "/legacy", {}, None),
        ], host=host)
        c = counts(origin_port)
        rep.dump({"upgraded": upgraded, "upgraded_cond": upgraded_cond, "legacy_count": c.get("GET /legacy")})
        rep.check(
            "v0.3.1 reads the entry written by v0.3.0",
            upgraded["body"] == "legacy-body" and c.get("GET /legacy") == 1
            and upgraded_cond[0].get("status") == 304 and upgraded_cond[1].get("body") == "legacy-body",
            f"body={upgraded['body']!r} age={upgraded['headers'].get('Age')} count={c.get('GET /legacy')} cond={upgraded_cond}",
        )
        written = http_req(new_port, "GET", "/newpath", host=host)
        new.stop()
        rolled, rolled_port = start_gleam(
            "j2-rollback",
            f"http://127.0.0.1:{origin_port}",
            cache="redis",
            redis_url=redis_url2,
            binary=GLEAM_OLD,
        )
        rollback = http_req(rolled_port, "GET", "/newpath", host=host)
        legacy_still = http_req(rolled_port, "GET", "/legacy", host=host)
        c = counts(origin_port)
        rep.dump({"written": written, "rollback": rollback, "legacy_still": legacy_still, "counts": {"newpath": c.get("GET /newpath"), "legacy": c.get("GET /legacy")}})
        rep.check(
            "v0.3.0 treats a v0.3.1 entry as a miss and still reads its own entry",
            written["body"] == "newpath-body" and rollback["body"] == "newpath-body" and c.get("GET /newpath") == 2
            and legacy_still["body"] == "legacy-body" and c.get("GET /legacy") == 1,
            f"newpath_count={c.get('GET /newpath')} legacy_count={c.get('GET /legacy')}",
        )
    finally:
        stop_origin(server, thread)
        stop_all()
    return rep.save(), rep.checks


def journey_freshness():
    rep = Report("j3-freshness")
    bad = os.environ.copy()
    bad.update({"TTL_MINUTES": "0", "ORIGIN_URL": "http://127.0.0.1:9", "PORT": "9", "CACHE_TYPE": "memory"})
    code, out = run_sync([str(GLEAM)], bad)
    rep.log(f"ttl 0 exit={code} output={out.strip()!r}")
    rep.check("zero ttl is rejected", code == 1 and "TTL_MINUTES" in out, out.strip())

    state = State()
    server, origin_port, thread = start_origin(state)
    try:
        gleam, gport = start_gleam("j3-gleam", f"http://127.0.0.1:{origin_port}", ttl="1")
        rep.log(f"origin={origin_port} gleam={gport} pid={gleam.pid}")
        t0 = time.time()
        heuristic = http_req(gport, "GET", "/heuristic")
        short = http_req(gport, "GET", "/short")
        bare = http_req(gport, "GET", "/bare-max-age")
        bare2 = http_req(gport, "GET", "/bare-max-age")
        multi = http_req(gport, "GET", "/multi-expires")
        multi2 = http_req(gport, "GET", "/multi-expires")
        c = counts(origin_port)
        rep.dump({"bare": bare, "bare2": bare2, "multi": multi, "multi2": multi2, "counts": c})
        rep.check(
            "bare max-age is not stored for the configured ttl",
            bare["body"] == "bare" and c.get("GET /bare-max-age") == 2,
            f"count={c.get('GET /bare-max-age')} age={bare2['headers'].get('Age')}",
        )
        rep.check(
            "multiple expires fields are not stored as fresh",
            multi["body"] == "expires" and c.get("GET /multi-expires") == 2,
            f"count={c.get('GET /multi-expires')} age={multi2['headers'].get('Age')}",
        )

        time.sleep(3)
        short2 = http_req(gport, "GET", "/short")
        heuristic2 = http_req(gport, "GET", "/heuristic")
        c = counts(origin_port)
        rep.dump({"short2": short2, "heuristic2": heuristic2, "counts": {"short": c.get("GET /short"), "heuristic": c.get("GET /heuristic")}})
        rep.check(
            "explicit max-age expires before the configured ttl",
            short["status"] == 200 and short2["body"] == "short-fresh" and c.get("GET /short") == 2,
            f"count={c.get('GET /short')} age={short2['headers'].get('Age')}",
        )
        rep.check(
            "heuristic entry is still fresh inside one minute",
            heuristic2["body"] == "heuristic-body" and c.get("GET /heuristic") == 1 and "Age" in heuristic2["headers"],
            f"count={c.get('GET /heuristic')} age={heuristic2['headers'].get('Age')}",
        )

        stop_origin(server, thread)
        cached = http_req(gport, "GET", "/heuristic", timeout=4)
        forced = http_req(gport, "GET", "/heuristic", headers={"Cache-Control": "no-cache"}, timeout=4)
        expired = http_req(gport, "GET", "/short", timeout=4)
        only = http_req(gport, "GET", "/heuristic", headers={"Cache-Control": "only-if-cached"}, timeout=4)
        rep.dump({"cached_origin_down": cached, "no_cache_origin_down": forced, "expired_origin_down": expired, "only": only})
        rep.check(
            "fresh cache hit succeeds while origin is down",
            cached["status"] == 200 and cached["body"] == "heuristic-body" and not cached["error"] and cached["elapsed"] < 2,
            cached,
        )
        rep.check(
            "no-cache does not reuse a fresh entry when origin is down",
            forced["status"] in (502, 504) and forced["body"] != "heuristic-body" and forced["elapsed"] < 3,
            forced,
        )
        rep.check(
            "expired entry does not hang when origin is down",
            expired["status"] in (502, 504) and expired["elapsed"] < 3 and not expired["error"],
            expired,
        )
        rep.check(
            "only-if-cached still serves the fresh entry",
            only["status"] == 200 and only["body"] == "heuristic-body",
            only,
        )

        server, origin_port, thread = start_origin(state)
        # The running gleam still points at the old origin port. Restart gleam against the new origin.
        gleam.stop()
        gleam, gport = start_gleam("j3-gleam-recovered", f"http://127.0.0.1:{origin_port}", ttl="1")
        before_short = counts(origin_port).get("GET /short", 0)
        recovered = http_req(gport, "GET", "/short")
        recovered2 = http_req(gport, "GET", "/short")
        short_delta = counts(origin_port).get("GET /short", 0) - before_short
        rep.check(
            "origin recovery serves and then caches",
            recovered["status"] == 200 and recovered["body"] == "short-fresh" and recovered2["body"] == "short-fresh"
            and short_delta == 1,
            f"delta={short_delta}",
        )

        # Wait out a one-minute heuristic lifetime on a fresh entry.
        before_h = counts(origin_port).get("GET /heuristic", 0)
        start = time.time()
        once = http_req(gport, "GET", "/heuristic")
        delay = 65 - (time.time() - start)
        if delay > 0:
            rep.log(f"waiting {delay:.1f}s for heuristic ttl")
            end = time.time() + delay
            while time.time() < end:
                beat()
                time.sleep(1)
        after = http_req(gport, "GET", "/heuristic")
        heuristic_delta = counts(origin_port).get("GET /heuristic", 0) - before_h
        rep.dump({"once": once, "after": after, "heuristic_delta": heuristic_delta, "waited": round(time.time() - start, 1)})
        rep.check(
            "heuristic entry expires at the configured one minute ttl",
            once["body"] == "heuristic-body" and after["body"] == "heuristic-body" and heuristic_delta == 2,
            f"delta={heuristic_delta} age={after['headers'].get('Age')} waited={round(time.time()-start,1)}",
        )
        rep.log(f"j3 elapsed from first gleam {time.time()-t0:.1f}s")
    finally:
        try:
            stop_origin(server, thread)
        except Exception:
            pass
        stop_all()
    return rep.save(), rep.checks


def main():
    beat()
    results = {}
    try:
        results["j1"] = journey_config_and_static()[1]
        results["j2"] = journey_redis()[1]
        results["j3"] = journey_freshness()[1]
    except Exception:
        traceback.print_exc()
        (EVIDENCE / "driver-error.txt").write_text(traceback.format_exc())
        raise
    finally:
        stop_all()
        summary = {name: checks for name, checks in results.items()}
        (EVIDENCE / "summary.json").write_text(json.dumps(summary, indent=2))
        failed = [
            f"{journey}: {check['name']}"
            for journey, checks in results.items()
            for check in checks
            if not check["ok"]
        ]
        print("FAILED CHECKS:")
        for item in failed:
            print(" -", item)
        print(f"failed_count={len(failed)}")


if __name__ == "__main__":
    main()
