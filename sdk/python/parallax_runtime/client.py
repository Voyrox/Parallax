"""Synchronous, thread-safe coordinator client using only the standard library."""

from __future__ import annotations

import base64
import http.client
import ipaddress
import json
import os
import ssl
import threading
import time
import urllib.error
import urllib.request
from pathlib import Path
from typing import Any, Callable, TypeVar
from urllib.parse import quote, urlsplit

from .models import Identity, Job, Migration, Module, Worker, parse

T = TypeVar("T")

_MAX_RESPONSE = 12 << 20
_MAX_ERROR = 4096
_MAX_CA_BUNDLE = 1 << 20
_RENEW_MARGIN = 15


class ParallaxError(Exception):
    """Base class for errors raised while talking to the coordinator."""


class APIError(ParallaxError):
    """The coordinator answered with an unsuccessful HTTP status."""

    def __init__(self, status: int, message: str) -> None:
        super().__init__(f"Parallax API returned HTTP {status}: {message}")
        self.status = status
        self.message = message


class TransportError(ParallaxError):
    """No usable response arrived. The request may still have taken effect."""


class JobFailedError(ParallaxError):
    """A job awaited with :meth:`Parallax.wait` failed."""

    def __init__(self, job: Job) -> None:
        super().__init__(f"job {job.id} failed: {job.error or 'unknown error'}")
        self.job = job


class _NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args: Any, **kwargs: Any) -> None:
        return None


def _origin(url: str) -> str:
    try:
        parts = urlsplit(url)
        host, port = parts.hostname, parts.port
    except ValueError:
        raise ValueError("invalid coordinator URL") from None
    if not host or "@" in parts.netloc or parts.path not in ("", "/") or parts.query or parts.fragment:
        raise ValueError("invalid coordinator URL")
    if parts.scheme != "https":
        try:
            loopback = host == "localhost" or ipaddress.ip_address(host).is_loopback
        except ValueError:
            loopback = False
        if parts.scheme != "http" or not loopback:
            raise ValueError("remote coordinator requires HTTPS")
    name = f"[{host}]" if ":" in host else host
    return f"{parts.scheme}://{name}" + ("" if port is None else f":{port}")


def _credential(value: str) -> str:
    value = value.strip()
    # Checked here because http.client includes rejected header values in its error.
    if any(not "!" <= c <= "~" for c in value):
        raise ValueError("credential contains invalid characters")
    return value


def _segment(value: str) -> str:
    if not value:
        raise ValueError("ID required")
    return quote(value, safe="")


def language_for_file(path: str | os.PathLike[str]) -> str:
    """Return the guest language for a module file or ``.zip`` dependency bundle."""
    name = os.fspath(path).lower()
    if name.endswith(".wasm.zip"):
        raise ValueError("Wasm modules do not support dependency bundles")
    languages = {
        ".wasm": "wasm",
        ".js": "javascript",
        ".mjs": "javascript",
        ".ts": "typescript",
        ".mts": "typescript",
        ".py": "python",
    }
    language = languages.get(os.path.splitext(name.removesuffix(".zip"))[1])
    if language is None:
        raise ValueError("unsupported module extension")
    return language


class Parallax:
    """Client for one coordinator. Instances can be shared between threads.

    ``refresh_token`` is exchanged for short-lived access tokens and takes
    precedence over ``token``. ``ca_file`` trusts only that PEM bundle and is
    re-read for each request, so it can be replaced atomically during rotation.
    ``timeout`` bounds each blocking network operation in seconds.
    """

    def __init__(
        self,
        url: str,
        token: str = "",
        *,
        refresh_token: str = "",
        ca_file: str | os.PathLike[str] | None = None,
        timeout: float = 15.0,
    ) -> None:
        self._url = _origin(url)
        self._token = _credential(token)
        self._refresh = _credential(refresh_token)
        if not self._token and not self._refresh:
            raise ValueError("Parallax token required")
        if not timeout > 0:
            raise ValueError("timeout must be positive")
        self._timeout = timeout
        self._ca_file = ca_file
        self._expires_at = 0.0
        self._renew_lock = threading.Lock()
        self._opener_lock = threading.Lock()
        self._pem: bytes | None = None
        self._opener: urllib.request.OpenerDirector | None = None

    def _connection(self) -> urllib.request.OpenerDirector:
        with self._opener_lock:
            if self._url.startswith("http:"):
                if self._opener is None:
                    # Never hand a plaintext loopback credential to an environment proxy.
                    self._opener = urllib.request.build_opener(_NoRedirect, urllib.request.ProxyHandler({}))
                return self._opener
            pem = None
            if self._ca_file is not None:
                with open(self._ca_file, "rb") as bundle:
                    pem = bundle.read(_MAX_CA_BUNDLE + 1)
            if self._opener is None or pem != self._pem:
                if pem is None:
                    context = ssl.create_default_context()
                else:
                    try:
                        if len(pem) > _MAX_CA_BUNDLE:
                            raise ValueError
                        # create_default_context falls back to the system roots for an empty bundle.
                        context = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
                        context.load_verify_locations(cadata=pem.decode("ascii"))
                        if not context.cert_store_stats()["x509"]:
                            raise ValueError
                    except (ValueError, ssl.SSLError):
                        raise ValueError("invalid coordinator CA bundle") from None
                context.minimum_version = max(context.minimum_version, ssl.TLSVersion.TLSv1_2)
                self._opener = urllib.request.build_opener(_NoRedirect, urllib.request.HTTPSHandler(context=context))
                self._pem = pem
            return self._opener

    def _send(self, token: str, method: str, path: str, body: Any = None) -> Any:
        headers = {"Authorization": "Bearer " + token, "Accept": "application/json"}
        data = None
        if body is not None:
            data = json.dumps(body).encode()
            headers["Content-Type"] = "application/json"
        elif method == "POST":
            data = b""
        request = urllib.request.Request(self._url + path, data=data, headers=headers, method=method)
        opener = self._connection()
        try:
            with opener.open(request, timeout=self._timeout) as response:
                raw = response.read(_MAX_RESPONSE + 1)
        except urllib.error.HTTPError as error:
            with error:
                raise APIError(error.code, _error_message(error)) from None
        except (OSError, http.client.HTTPException) as error:
            raise TransportError(f"{method} {path}: {error}") from error
        if len(raw) > _MAX_RESPONSE:
            raise TransportError(f"{method} {path}: response exceeds limit")
        try:
            return json.loads(raw)
        except ValueError as error:
            raise TransportError(f"{method} {path}: invalid JSON response") from error

    def _access_token(self) -> str:
        if not self._refresh:
            return self._token
        with self._renew_lock:
            if self._expires_at > time.time() + _RENEW_MARGIN:
                return self._token
            try:
                access = self._send(self._refresh, "POST", "/v1/auth/renew")
            except (APIError, TransportError) as error:
                transient = not isinstance(error, APIError) or error.status >= 500
                if transient and self._expires_at > time.time():
                    return self._token
                raise
            try:
                token, expires_at = _credential(access["token"]), float(access["expires_at"])
            except (KeyError, TypeError, ValueError, AttributeError):
                raise ParallaxError("invalid session renewal response") from None
            if not token or not expires_at > time.time():
                raise ParallaxError("invalid session renewal response")
            self._token, self._expires_at = token, expires_at
            return token

    def _request(self, build: Callable[[Any], T], method: str, path: str, body: Any = None) -> T:
        data = self._send(self._access_token(), method, path, body)
        try:
            return build(data)
        except (TypeError, ValueError, AttributeError) as error:
            raise TransportError(f"{method} {path}: unexpected response") from error

    def deploy(self, name: str, language: str, source: str | bytes) -> Module:
        """Deploy ``wasm``, ``javascript``, ``typescript`` or ``python`` guest code."""
        code = source.encode() if isinstance(source, str) else source
        body = {"name": name, "language": language, "code": base64.b64encode(code).decode()}
        return self._request(lambda d: parse(Module, d), "POST", "/v1/modules", body)

    def deploy_file(self, name: str, path: str | os.PathLike[str]) -> Module:
        """Deploy a module file, inferring its language from the extension."""
        return self.deploy(name, language_for_file(path), Path(path).read_bytes())

    def submit(self, module: str, input: Any, node: str | None = None) -> Job:
        """Submit JSON input for a script guest."""
        return self.submit_bytes(module, json.dumps(input, ensure_ascii=False, allow_nan=False).encode(), node)

    def submit_bytes(self, module: str, input: bytes, node: str | None = None) -> Job:
        """Submit raw guest input, such as the binary input of a Wasm guest."""
        body = {"module": module, "input": base64.b64encode(input).decode()}
        if node:
            body["node"] = node
        return self._request(Job.from_dict, "POST", "/v1/jobs", body)

    def job(self, id: str) -> Job:
        """Fetch the current state of a job."""
        return self._request(Job.from_dict, "GET", "/v1/jobs/" + _segment(id))

    def wait(self, id: str, *, interval: float = 0.5, timeout: float | None = None) -> Job:
        """Poll until a job completes.

        Raises :class:`JobFailedError` if it fails and :class:`TimeoutError` if it
        is still running after ``timeout`` seconds. The job itself keeps running.
        """
        if not interval > 0:
            raise ValueError("poll interval must be positive")
        deadline = None if timeout is None else time.monotonic() + timeout
        while True:
            job = self.job(id)
            if job.status == "completed":
                return job
            if job.status == "failed":
                raise JobFailedError(job)
            delay = interval
            if deadline is not None:
                delay = min(interval, deadline - time.monotonic())
                if delay <= 0:
                    raise TimeoutError(f"job {id} is still {job.status}")
            time.sleep(delay)

    def _move(self, action: str, id: str, target: str, request_id: str | None) -> Job:
        body = {"target": target}
        if request_id:
            body["request_id"] = request_id
        return self._request(Job.from_dict, "POST", f"/v1/jobs/{_segment(id)}/{action}", body)

    def migrate(self, id: str, target: str, request_id: str | None = None) -> Job:
        """Request a live handoff to another worker."""
        return self._move("migrations", id, target, request_id)

    def recover(self, id: str, target: str, request_id: str | None = None) -> Job:
        """Move a job away from a worker whose lease expired."""
        return self._move("recover", id, target, request_id)

    def migration(self, id: str) -> Migration:
        """Fetch the latest migration of a job."""
        return self._request(lambda d: parse(Migration, d), "GET", f"/v1/jobs/{_segment(id)}/migration")

    def cancel_migration(self, id: str) -> Migration:
        """Cancel a migration that has not transferred ownership yet."""
        return self._request(lambda d: parse(Migration, d), "POST", f"/v1/jobs/{_segment(id)}/migration/cancel")

    def whoami(self) -> Identity:
        """Return the identity behind the current credentials."""
        return self._request(lambda d: parse(Identity, d), "GET", "/v1/auth/me")

    def nodes(self) -> list[Worker]:
        """List registered workers."""
        return self._request(lambda d: [Worker.from_dict(n) for n in d], "GET", "/v1/nodes")

    def node(self, id: str) -> Worker:
        """Fetch the status of one worker."""
        return self._request(Worker.from_dict, "GET", f"/v1/nodes/{_segment(id)}/status")

    def drain(self, id: str) -> Worker:
        """Stop placing jobs on a worker and move its jobs elsewhere."""
        return self._request(Worker.from_dict, "POST", f"/v1/nodes/{_segment(id)}/drain")

    def resume(self, id: str) -> Worker:
        """Return a drained worker to service."""
        return self._request(Worker.from_dict, "POST", f"/v1/nodes/{_segment(id)}/resume")


def _error_message(error: urllib.error.HTTPError) -> str:
    try:
        message = json.loads(error.read(_MAX_ERROR))["error"]
        if isinstance(message, str) and message:
            return message
    except (OSError, http.client.HTTPException, ValueError, KeyError, TypeError):
        pass  # The status alone is still a usable error.
    return http.client.responses.get(error.code, "unknown error")
