import base64
import contextlib
import json
import tempfile
import threading
import time
import unittest
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from unittest import mock

from parallax_runtime import APIError, JobFailedError, Parallax, ParallaxError, TransportError, language_for_file

JOB = {"id": "abc", "module": "m", "owner": "a", "generation": 1, "sequence": 0, "status": "running"}
MIGRATION = {"id": "x", "job_id": "abc", "source": "a", "destination": "b", "generation": 1, "sequence": 2,
             "status": "requested", "recovery": False, "created_at": "t", "updated_at": "t", "deadline": "t"}
WORKER = {"id": "node-b", "online": True, "draining": False, "last_seen": "t", "languages": ["wasm"],
          "resources": {"cpu_percent": 1.5, "memory_available": 1, "memory_total": 2, "scope": "host"}}


@contextlib.contextmanager
def coordinator(respond):
    """Serve respond(method, path, token, body) -> (status, payload) and record the calls."""
    calls = []

    class Handler(BaseHTTPRequestHandler):
        def handle_request(self):
            raw = self.rfile.read(int(self.headers.get("Content-Length") or 0))
            call = (self.command, self.path, self.headers["Authorization"], json.loads(raw) if raw else None)
            calls.append(call)
            status, payload = respond(*call)
            data = payload if isinstance(payload, bytes) else json.dumps(payload).encode()
            self.send_response(status)
            if status == 302:
                self.send_header("Location", "/elsewhere")
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)

        do_GET = do_POST = handle_request

        def log_message(self, *args):
            pass

    server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    thread = threading.Thread(target=server.serve_forever, kwargs={"poll_interval": 0.01})
    thread.start()
    try:
        yield f"http://127.0.0.1:{server.server_port}", calls
    finally:
        server.shutdown()
        thread.join()
        server.server_close()


class ConfigurationTest(unittest.TestCase):
    def test_origin(self):
        for url in ("https://runtime.example.com", "https://runtime.example.com:8443/", "http://localhost:8080",
                    "http://127.0.0.1:8080", "http://[::1]:8080"):
            with self.subTest(url):
                Parallax(url, "secret")
        for url in ("http://runtime.example.com", "https://runtime.example.com/path", "https://u:p@runtime.example.com",
                    "https://runtime.example.com?q=1", "https://runtime.example.com#f", "https://runtime.example.com:bad",
                    "ftp://localhost", "http://127.0.0.1.example.com", "runtime.example.com", ""):
            with self.subTest(url), self.assertRaises(ValueError):
                Parallax(url, "secret")

    def test_credentials(self):
        for token in ("", "  "):
            with self.assertRaises(ValueError):
                Parallax("https://runtime.example.com", token)
        with self.assertRaises(ValueError) as caught:
            Parallax("https://runtime.example.com", "sec\r\nret")
        self.assertNotIn("ret", str(caught.exception).replace("credential", ""))
        with self.assertRaises(ValueError):
            Parallax("https://runtime.example.com", "secret", timeout=0)

    def test_invalid_ca_bundle(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "ca.crt"
            client = Parallax("https://127.0.0.1:1", "secret", ca_file=path)
            with self.assertRaises(FileNotFoundError):
                client.nodes()
            for content in (b"", b"not a certificate", b"\xff"):
                path.write_bytes(content)
                with self.subTest(content), self.assertRaisesRegex(ValueError, "CA bundle"):
                    client.nodes()

    def test_language_for_file(self):
        for path, language in (("a.wasm", "wasm"), ("a.mjs", "javascript"), ("A.TS", "typescript"), ("a.py.zip", "python")):
            self.assertEqual(language_for_file(path), language)
        for path in ("a.wasm.zip", "a.zip", "a.txt"):
            with self.subTest(path), self.assertRaises(ValueError):
                language_for_file(path)


class RequestTest(unittest.TestCase):
    def test_endpoints(self):
        def respond(method, path, token, body):
            if path.endswith("/migration") or path.endswith("/cancel"):
                return 200, MIGRATION
            if path == "/v1/nodes":
                return 200, [WORKER]
            if path.startswith("/v1/nodes/"):
                return 200, WORKER
            if path == "/v1/auth/me":
                return 200, {"role": "operator", "sub": "me", "iat": 1}
            if path == "/v1/modules":
                return 201, {"name": "m", "digest": "d", "language": "python"}
            return 200, {**JOB, "future_field": 1}

        with coordinator(respond) as (url, calls):
            client = Parallax(url, " secret\n")
            self.assertEqual(client.deploy("m", "python", "é").digest, "d")
            self.assertEqual(client.submit("m", {"word": "こんにちは"}, "node-a").id, "abc")
            client.job("a/b")
            client.migrate("abc", "node-b", "request1")
            client.recover("abc", "node-b")
            self.assertEqual(client.migration("abc").destination, "b")
            client.cancel_migration("abc")
            self.assertEqual(client.nodes()[0].resources.cpu_percent, 1.5)
            self.assertEqual(client.node("node-b").languages, ("wasm",))
            client.drain("node-b")
            client.resume("node-b")
            self.assertEqual(client.whoami().role, "operator")
        self.assertEqual({call[2] for call in calls}, {"Bearer secret"})
        self.assertEqual(base64.b64decode(calls[0][3]["code"]).decode(), "é")
        self.assertEqual(json.loads(base64.b64decode(calls[1][3]["input"])), {"word": "こんにちは"})
        self.assertEqual(calls[1][3]["node"], "node-a")
        self.assertEqual([call[:2] for call in calls[2:]], [
            ("GET", "/v1/jobs/a%2Fb"),
            ("POST", "/v1/jobs/abc/migrations"),
            ("POST", "/v1/jobs/abc/recover"),
            ("GET", "/v1/jobs/abc/migration"),
            ("POST", "/v1/jobs/abc/migration/cancel"),
            ("GET", "/v1/nodes"),
            ("GET", "/v1/nodes/node-b/status"),
            ("POST", "/v1/nodes/node-b/drain"),
            ("POST", "/v1/nodes/node-b/resume"),
            ("GET", "/v1/auth/me"),
        ])
        self.assertEqual(calls[3][3], {"target": "node-b", "request_id": "request1"})
        self.assertEqual(calls[4][3], {"target": "node-b"})

    def test_bytes_are_preserved(self):
        raw = bytes((0, 255, 123, 128))
        with coordinator(lambda m, p, t, body: (201, {**JOB, "result": body["input"]})) as (url, _):
            self.assertEqual(Parallax(url, "secret").submit_bytes("m", raw).result, raw)

    def test_input_must_be_json(self):
        client = Parallax("https://runtime.example.com", "secret")
        for value in (float("nan"), object()):
            with self.subTest(value), self.assertRaises((TypeError, ValueError)):
                client.submit("m", value)
        with self.assertRaises(ValueError):
            client.job("")

    def test_errors(self):
        responses = {
            "/v1/jobs/conflict": (409, {"error": "conflict"}),
            "/v1/jobs/plain": (403, b"<html>"),
            "/v1/jobs/redirect": (302, b""),
            "/v1/jobs/garbage": (200, b"{"),
            "/v1/jobs/shape": (200, {"id": "abc"}),
        }
        with coordinator(lambda m, path, t, b: responses[path]) as (url, calls):
            client = Parallax(url, "secret")
            for name, status, message in (("conflict", 409, "conflict"), ("plain", 403, "Forbidden"), ("redirect", 302, "Found")):
                with self.subTest(name), self.assertRaises(APIError) as caught:
                    client.job(name)
                self.assertEqual((caught.exception.status, caught.exception.message), (status, message))
            for name in ("garbage", "shape"):
                with self.subTest(name), self.assertRaises(TransportError):
                    client.job(name)
        self.assertEqual(len(calls), 5)
        with self.assertRaises(TransportError):
            client.job("closed")

    def test_loopback_ignores_environment_proxy(self):
        with coordinator(lambda *_: (200, JOB)) as (url, _), mock.patch.dict("os.environ", {"http_proxy": "http://127.0.0.1:1", "no_proxy": ""}):
            self.assertEqual(Parallax(url, "secret").job("abc").id, "abc")

    def test_wait(self):
        states = iter([JOB, {**JOB, "status": "completed", "result": base64.b64encode(b"125").decode()},
                       {**JOB, "status": "failed", "error": "boom"}])
        with coordinator(lambda *_: (200, next(states, JOB))) as (url, _):
            client = Parallax(url, "secret")
            self.assertEqual(client.wait("abc", interval=0.01).json(), 125)
            with self.assertRaisesRegex(JobFailedError, "boom") as caught:
                client.wait("abc")
            self.assertEqual(caught.exception.job.status, "failed")
            with self.assertRaises(TimeoutError):
                client.wait("abc", interval=0.01, timeout=0.05)
            with self.assertRaises(ValueError):
                client.wait("abc", interval=0)


class RenewalTest(unittest.TestCase):
    def test_concurrent_requests_renew_once(self):
        def respond(method, path, token, body):
            if path == "/v1/auth/renew":
                time.sleep(0.05)
                return 200, {"token": "access", "expires_at": time.time() + 60}
            return 200, JOB

        with coordinator(respond) as (url, calls):
            client = Parallax(url, refresh_token="session")
            threads = [threading.Thread(target=client.job, args=("abc",)) for _ in range(8)]
            for thread in threads:
                thread.start()
            for thread in threads:
                thread.join()
        self.assertEqual(calls[0][:3], ("POST", "/v1/auth/renew", "Bearer session"))
        self.assertEqual([call[2] for call in calls[1:]], ["Bearer access"] * 8)

    def test_failed_renewal(self):
        status = [200]

        def respond(method, path, token, body):
            if path != "/v1/auth/renew":
                return 200, JOB
            return status[0], {"token": "access", "expires_at": time.time() + 10}

        with coordinator(respond) as (url, _):
            client = Parallax(url, refresh_token="session")
            client.job("abc")
            status[0] = 503
            client.job("abc")  # The current access token is still valid.
            status[0] = 401
            with self.assertRaises(APIError) as caught:
                client.job("abc")
            self.assertEqual(caught.exception.status, 401)

    def test_invalid_renewal(self):
        for payload in ({}, [], {"token": "", "expires_at": 9e12}, {"token": "a", "expires_at": 1}, {"token": 1, "expires_at": 9e12}):
            with self.subTest(payload), coordinator(lambda *_: (200, payload)) as (url, calls):
                with self.assertRaises(ParallaxError):
                    Parallax(url, refresh_token="session").job("abc")
                self.assertEqual(len(calls), 1)


if __name__ == "__main__":
    unittest.main()
