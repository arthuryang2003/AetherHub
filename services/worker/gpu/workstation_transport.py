"""Bounded, TLS-verified one-shot requests to the deployed AetherHub control plane."""
from __future__ import annotations

import contextlib
import http.client
import json
import re
import ssl
from urllib.error import HTTPError, URLError
from urllib.request import HTTPSHandler, HTTPRedirectHandler, Request, build_opener

PUBLIC_ORIGIN = 'https://43.142.18.248:18443'
WORKER_PREFIX = '/api/gpu/worker'
WORKER_ROUTE = re.compile(r'/api/gpu/worker(?:/[A-Za-z0-9_-]{1,128}){0,3}\Z', flags=re.ASCII)
WORKER_TOKEN = re.compile(r'[A-Za-z0-9._~+-]{32,256}\Z', flags=re.ASCII)
MAX_BODY = 16384


class WorkerTransportError(Exception):
    """Safe error; does not contain requests, credentials, raw upstream text or URLs."""


class NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


def _unique_object(pairs):
    value = dict(pairs)
    if len(value) != len(pairs):
        raise ValueError('duplicate keys')
    return value


class WorkstationTransport:
    def __init__(self, token: str, *, opener=None):
        if not WORKER_TOKEN.fullmatch(token):
            raise WorkerTransportError('invalid workstation credential format')
        self._token = token
        if opener is None:
            context = ssl.create_default_context()
            context.minimum_version = ssl.TLSVersion.TLSv1_2
            # Standard operator-approved proxy configuration remains in effect.
            opener = build_opener(HTTPSHandler(context=context), NoRedirect())
        self._opener = opener

    def request(self, method: str, path: str, body: dict | None = None, *, lease: str | None = None) -> dict:
        if method not in ('GET', 'POST') or not WORKER_ROUTE.fullmatch(path) or (method == 'GET' and body is not None):
            raise WorkerTransportError('invalid workstation request')
        data = None if body is None else json.dumps(body, ensure_ascii=True, separators=(',', ':'), allow_nan=False).encode('ascii')
        if data is not None and len(data) > MAX_BODY:
            raise WorkerTransportError('workstation request is too large')
        headers = {'Authorization': 'Bearer ' + self._token, 'Accept': 'application/json', 'Accept-Encoding': 'identity', 'Cache-Control': 'no-store'}
        if method == 'POST':
            headers['Origin'] = PUBLIC_ORIGIN
        if lease is not None:
            if not WORKER_TOKEN.fullmatch(lease) or not path.startswith(WORKER_PREFIX + '/jobs/'):
                raise WorkerTransportError('invalid workstation lease')
            headers['GPU-Lease'] = lease
        if data is not None:
            headers['Content-Type'] = 'application/json'
        req = Request(PUBLIC_ORIGIN + path, headers=headers, data=data, method=method)
        try:
            with self._opener.open(req, timeout=4) as response:
                if response.status == 204:
                    return {}
                if response.status not in (200, 201) or response.headers.get_content_type() != 'application/json':
                    raise WorkerTransportError('workstation response unavailable')
                encoding = response.headers.get('Content-Encoding', 'identity')
                if encoding.lower() != 'identity':
                    raise WorkerTransportError('workstation response unavailable')
                data = response.read(MAX_BODY + 1)
                if len(data) > MAX_BODY:
                    raise WorkerTransportError('workstation response is too large')
                parsed = json.loads(data.decode('utf-8'), object_pairs_hook=_unique_object)
                if type(parsed) is not dict:
                    raise WorkerTransportError('workstation response unavailable')
                return parsed
        except HTTPError as exc:
            code = exc.code
            with contextlib.suppress(OSError):
                exc.close()
            # Never read or print an error response body. A POST transmission
            # whose replay safety is unknown must not occur a second time.
            raise WorkerTransportError(f'workstation request unsuccessful (HTTP {code}); do not automatically resend') from None
        except (URLError, OSError, http.client.HTTPException, ValueError, RecursionError):
            raise WorkerTransportError('workstation response unconfirmed; do not automatically resend') from None
