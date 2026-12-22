"""Bounded, fixed-origin calls; external responses are untrusted data."""
from __future__ import annotations

import asyncio
import json
import os
import re
from dataclasses import dataclass
from typing import Any

import httpx

GITHUB_BASE = "https://api.github.com"
K1KN_VERSION = "2026-11-01"
MAX_RESPONSE_BYTES = 512 * 1024


class UpstreamError(Exception):
    def __init__(self, reason: str):
        super().__init__(reason)
        self.reason = reason


def timeout_setting(name: str, default: float) -> float:
    try:
        value = float(os.getenv(name, ""))
    except ValueError:
        return default
    return value if 0.05 <= value <= 15 else default


@dataclass(frozen=True, repr=False)
class Settings:
    internal_secret: str = ""
    github_token: str = ""
    k1kn_key: str = ""
    k1kn_model: str = ""
    github_timeout: float = 4.0
    k1kn_timeout: float = 5.0
    k1kn_gateway_secret: str = ""
    k1kn_cost_limit: int = 0

    @classmethod
    def from_env(cls) -> Settings:
        model = os.getenv("K1KN_MODEL", "").strip()
        raw_cost_limit = os.getenv("K1KN_MAX_USD_MICROUNITS", "")
        return cls(
            internal_secret=os.getenv("RUNTIME_SECRET", ""),
            github_token=os.getenv("GITHUB_TOKEN", "").strip(),
            k1kn_key=os.getenv("K1KN_API_KEY", "").strip(),
            k1kn_model=model if re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9_./:-]{0,99}", model) else "",
            github_timeout=timeout_setting("AGENT_GITHUB_TIMEOUT", 4.0),
            k1kn_timeout=timeout_setting("AGENT_K1KN_TIMEOUT", 5.0),
            k1kn_gateway_secret=os.getenv("K1KN_GATEWAY_SECRET", ""),
            k1kn_cost_limit=int(raw_cost_limit) if re.fullmatch(r"[0-9]{1,9}", raw_cost_limit) else 0,
        )

    @property
    def k1kn_enabled(self) -> bool:
        return bool(self.k1kn_key and re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9_./:-]{0,99}", self.k1kn_model)
                    and len(self.k1kn_gateway_secret) >= 32 and self.k1kn_gateway_secret != self.internal_secret
                    and 0 < self.k1kn_cost_limit <= 1_000_000)


async def request_json(client: httpx.AsyncClient, method: str, url: str, deadline: float, **kwargs: Any) -> Any:
    async def fetch() -> Any:
        async with client.stream(method, url, timeout=httpx.Timeout(deadline), follow_redirects=False, **kwargs) as response:
            if response.status_code == 404:
                raise UpstreamError("not_found")
            if response.status_code == 429 or (
                response.status_code == 403 and response.headers.get("X-RateLimit-Remaining") == "0"
            ):
                raise UpstreamError("rate_limited")
            if response.status_code != 200:
                raise UpstreamError("unavailable")
            if response.headers.get("Content-Encoding", "identity").lower() != "identity":
                raise UpstreamError("invalid_response")
            payload = bytearray()
            async for chunk in response.aiter_bytes():
                payload.extend(chunk)
                if len(payload) > MAX_RESPONSE_BYTES:
                    raise UpstreamError("invalid_response")
            try:
                return json.loads(payload)
            except (ValueError, RecursionError):
                raise UpstreamError("invalid_response") from None

    try:
        return await asyncio.wait_for(fetch(), timeout=deadline)
    except (asyncio.TimeoutError, httpx.TimeoutException):
        raise UpstreamError("timeout") from None
    except (httpx.HTTPError, UnicodeError, ValueError):
        raise UpstreamError("unavailable") from None


async def github_repository(client: httpx.AsyncClient, settings: Settings, path: str) -> dict:
    headers = {
        "Accept": "application/vnd.github+json",
        "X-GitHub-Api-Version": "2022-11-28",
    }
    if settings.github_token:
        headers["Authorization"] = f"Bearer {settings.github_token}"
    data = await request_json(client, "GET", f"{GITHUB_BASE}/repos/{path}", settings.github_timeout, headers=headers)
    if not isinstance(data, dict):
        raise UpstreamError("invalid_response")
    return data
