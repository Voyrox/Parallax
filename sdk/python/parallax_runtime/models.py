"""Typed coordinator responses. Unknown response fields are ignored."""

from __future__ import annotations

import base64
import json
from dataclasses import dataclass, fields
from typing import Any, Mapping, TypeVar

T = TypeVar("T")


def parse(cls: type[T], data: Mapping[str, Any], **decoded: Any) -> T:
    known = {f.name for f in fields(cls)}  # type: ignore[arg-type]
    return cls(**{**{k: v for k, v in data.items() if k in known}, **decoded})


def _bytes(value: str | None) -> bytes | None:
    return None if value is None else base64.b64decode(value, validate=True)


@dataclass(frozen=True)
class Job:
    """A job snapshot. Byte fields are already decoded from base64."""

    id: str
    module: str
    owner: str
    generation: int
    sequence: int
    status: str
    """``running``, ``completed`` or ``failed``."""
    target: str | None = None
    input: bytes | None = None
    input_digest: str | None = None
    state: bytes | None = None
    state_digest: str | None = None
    result: bytes | None = None
    error: str | None = None

    def json(self) -> Any:
        """Decode the JSON result of a script guest, or return None without a result."""
        return None if self.result is None else json.loads(self.result)

    @classmethod
    def from_dict(cls, data: Mapping[str, Any]) -> Job:
        return parse(cls, data, **{k: _bytes(data.get(k)) for k in ("input", "state", "result")})


@dataclass(frozen=True)
class Migration:
    """A durable handoff record. Timestamps are RFC 3339 strings."""

    id: str
    job_id: str
    source: str
    destination: str
    generation: int
    sequence: int
    status: str
    """``requested``, ``preparing``, ``committed``, ``activated``, ``completed``, ``aborted`` or ``recovery_required``."""
    recovery: bool
    created_at: str
    updated_at: str
    deadline: str
    request_id: str | None = None
    state_digest: str | None = None
    preparing_at: str | None = None
    committed_at: str | None = None
    activated_at: str | None = None
    resumed_at: str | None = None
    error: str | None = None


@dataclass(frozen=True)
class Resources:
    """The latest resource sample reported by a worker."""

    cpu_percent: float
    memory_available: int
    memory_total: int
    scope: str


@dataclass(frozen=True)
class Worker:
    """A registered worker and its lifecycle status."""

    id: str
    online: bool
    draining: bool
    last_seen: str
    manual_drain: bool = False
    running_jobs: int = 0
    reserved_jobs: int = 0
    languages: tuple[str, ...] = ()
    resource_at: str | None = None
    resources: Resources | None = None

    @classmethod
    def from_dict(cls, data: Mapping[str, Any]) -> Worker:
        resources = data.get("resources")
        return parse(
            cls,
            data,
            languages=tuple(data.get("languages") or ()),
            resources=None if resources is None else parse(Resources, resources),
        )


@dataclass(frozen=True)
class Identity:
    """The identity behind the current credentials."""

    role: str
    sub: str
    jti: str | None = None
    exp: int | None = None


@dataclass(frozen=True)
class Module:
    """A deployed, content-addressed module."""

    name: str
    digest: str
    language: str = "wasm"
