import asyncio
import json

import httpx
import pytest
from fastapi.testclient import TestClient

from app import MAX_BODY_BYTES, create_app
from k1kn import NATIVE, POINTS_PER_CALL
from upstream import Settings

SECRET = "service-only"
KEY = "fixture-only-k1kn-example"
TOKEN = "fixture-only-github-example"
AUTH = {"X-Runtime-Secret": SECRET}
GITHUB_BODY = {
    "private": False, "html_url": "https://github.com/demo/copy", "language": "Python", "license": {"spdx_id": "MIT"},
}


def client(handler, **settings):
    return TestClient(create_app(Settings(internal_secret=SECRET, **settings), httpx.MockTransport(handler)))


def test_health_unprivileged_and_auth_fail_closed():
    with TestClient(create_app(Settings())) as api:
        assert api.get("/healthz").json() == {"status": "ok"}
        assert api.get("/docs").status_code == 404
        assert api.post("/recommend", headers=AUTH, json={"query": "直播"}).status_code == 401
    with client(lambda _: pytest.fail("unexpected upstream call")) as api:
        assert api.post("/script", content=b"not-json").status_code == 401
        assert api.post("/script", headers=[("X-Runtime-Secret", SECRET)] * 2, json={"product": "茶"}).status_code == 401
        assert api.post("/analyze", headers=AUTH, json={"repo_url": "https://169.254.169.254/org/repo"}).status_code == 422
        malformed = api.post("/script", headers=AUTH, json={"product": {"secret": KEY}})
        assert malformed.status_code == 422 and KEY not in malformed.text
        assert api.post("/script", headers=AUTH, content=b"x" * (MAX_BODY_BYTES + 1)).status_code == 413


def test_recommend_catalog_and_template_ignore_model_without_verified_run():
    with client(lambda _: pytest.fail("unexpected upstream call"), k1kn_key=KEY, k1kn_model="provider-model") as api:
        query = {"query": "想直播卖茶", "catalog": [{"id": "copywriter", "name": "文案", "kind": "copy", "version": "1.0"}]}
        response = api.post("/recommend", headers=AUTH, json=query)
        assert response.json()["app_id"] == "copywriter"
        assert response.headers["Cache-Control"] == "no-store"
        response = api.post("/script", headers=AUTH, json={"product": "茶", "prompt": "直播口播"})
        assert response.json()["source"] == "template" and "茶" in response.json()["text"]
        response = api.post("/script", headers=AUTH, json={"product": KEY, "run_id": "run-1"})
        assert response.json()["source"] == "template" and KEY not in response.text


@pytest.mark.parametrize(
    ("query", "visible", "match", "expected"),
    [
        ("数字人试播", ["livetalking", "copywriter"], "exact", {"livetalking"}),
        ("数字人试播", ["digital-human", "copywriter"], "none", set()),
        ("只写商品文案，不直播", ["livetalking", "copywriter"], "exact", {"copywriter"}),
        ("数字人直播，准备文案，检查 CSV，查知识库",
         ["livetalking", "copywriter", "csv-insights", "knowledge-digest"],
         "choices", {"livetalking", "copywriter", "csv-insights"}),
        ("不明确的请求", ["livetalking"], "none", set()),
        ("数字人直播", [], "none", set()),
    ],
)
def test_candidate_recommendation_uses_only_the_supplied_catalog(query, visible, match, expected):
    kinds = {"livetalking": "live", "digital-human": "live", "copywriter": "copy",
             "csv-insights": "offline", "knowledge-digest": "offline"}
    catalog = [{"id": app_id, "name": app_id, "kind": kinds[app_id]} for app_id in visible]
    with client(lambda _: pytest.fail("recommendation must not call a provider")) as api:
        response = api.post("/recommend", headers=AUTH, json={
            "query": query, "catalog": catalog, "response_format": "candidates",
        })
    assert response.status_code == 200
    result = response.json()
    assert result["match"] == match
    assert len(result["candidates"]) == len(expected)
    assert {candidate["app_id"] for candidate in result["candidates"]} == expected
    for candidate in result["candidates"]:
        assert candidate["reason"]
        assert set(candidate["prefill"]) == {"product", "script"}


def test_read_only_public_github_metadata_and_own_credentials():
    def handle(request):
        assert request.method == "GET" and str(request.url) == "https://api.github.com/repos/demo/copy"
        assert request.headers["Authorization"] == f"Bearer {TOKEN}"
        assert request.headers["X-GitHub-Api-Version"] == "2022-11-28"
        assert "X-Runtime-Secret" not in request.headers and not request.content
        return httpx.Response(200, json={**GITHUB_BODY, "description": f"Never expose: {TOKEN}"})

    with client(handle, github_token=TOKEN) as api:
        result = api.post("/analyze", headers=AUTH, json={"repo_url": "https://github.com/demo/copy.git", "known_sources": ["https://github.com/DEMO/copy"]})
        assert result.status_code == 200 and TOKEN not in result.text
        assert not result.json()["allowed"] and result.json()["duplicate"]


def test_github_redirect_is_never_followed_and_private_not_disclosed():
    count = 0

    def handle(request):
        nonlocal count
        count += 1
        if count == 1:
            return httpx.Response(302, headers={"Location": "https://example.com/not-allowed"}, text=TOKEN)
        return httpx.Response(200, json={**GITHUB_BODY, "private": True})

    with client(handle, github_token=TOKEN) as api:
        body = {"repo_url": "https://github.com/demo/copy"}
        response = api.post("/analyze", headers=AUTH, json=body)
        assert count == 1 and response.status_code == 502 and TOKEN not in response.text
        response = api.post("/analyze", headers=AUTH, json=body)
        assert count == 2 and response.status_code == 404 and "MIT" not in response.text


def test_github_total_deadline_cancels_pending_request():
    cancelled = []

    async def handle(_):
        try:
            await asyncio.sleep(0.5)
        finally:
            cancelled.append(True)

    with client(handle, github_timeout=0.05) as api:
        response = api.post("/analyze", headers=AUTH, json={"repo_url": "https://github.com/demo/copy"})
        assert response.status_code == 504 and response.json()["error"]["code"] == "github_timeout"
        assert cancelled == [True]


GATEWAY = 'fixture-gateway-secret-not-real-0001'
GW_AUTH = {'X-Runtime-Secret': GATEWAY}
K1KN_ROUTE = '/internal/k1kn/complete'
PAYLOAD = {'run_id': 'run-1', 'request_id': 'req_local1', 'product': '茶', 'prompt': '标题', 'authorized_points': POINTS_PER_CALL}
K1KN_CONFIG = {'k1kn_key': KEY, 'k1kn_model': 'provider-model', 'k1kn_gateway_secret': GATEWAY, 'k1kn_cost_limit': 1000}
RECEIPT = {'id': 'req_external1', 'status': 'completed', 'output_text': f'商品草稿 {KEY}',
           'billing': {'asset': 'USD', 'reserved_microunits': '120', 'settled_microunits': '100'}}


def test_k1kn_native_transport_stable_id_and_cost_redaction():
    calls = []
    def handle(request):
        calls.append(request)
        assert str(request.url) == NATIVE and request.method == 'POST'
        assert request.headers['Authorization'] == f'Bearer {KEY}'
        assert request.headers['K1KN-API-Version'] == '2026-11-01'
        assert request.headers['Idempotency-Key'] == PAYLOAD['request_id']
        assert 'X-Runtime-Secret' not in request.headers and KEY.encode() not in request.content
        body = json.loads(request.content)
        assert body['model'] == 'provider-model' and body['stream'] is False
        assert body['max_output_tokens'] == 256 and 'run-1' not in str(body)
        return httpx.Response(200, json=RECEIPT)

    with client(handle, **K1KN_CONFIG) as api:
        assert api.post(K1KN_ROUTE, headers=AUTH, json=PAYLOAD).status_code == 401
        assert api.post(K1KN_ROUTE, headers={**GW_AUTH,'Origin':'https://unknown.invalid'}, json=PAYLOAD).status_code == 401
        assert api.post(K1KN_ROUTE, headers=GW_AUTH, json={**PAYLOAD,'authorized_points': 0}).status_code == 422
        assert api.post(K1KN_ROUTE, headers=GW_AUTH, json={**PAYLOAD,'authorized_points': str(POINTS_PER_CALL)}).status_code == 422
        assert api.post(K1KN_ROUTE, headers=GW_AUTH, json={**PAYLOAD,'product': KEY}).status_code == 422
        assert api.post('/script', headers=AUTH, json={'product': '茶', 'run_id': 'run-1'}).json()['source'] == 'template'
        assert len(calls) == 0
        response = api.post(K1KN_ROUTE, headers=GW_AUTH, json=PAYLOAD)
        assert response.status_code == 200 and response.json()['source'] == 'k1kn' and KEY not in response.text
        assert response.json()['cost_microunits'] == 100 and response.json()['upstream_request_id'] == 'req_external1'
        assert len(calls) == 1


@pytest.mark.parametrize('failure', ['timeout', 'large', 'bad_json', 'redirect', 'rate_limit', 'ceiling', 'missing_cost'])
def test_k1kn_unconfirmed_never_falls_back_or_retries(failure):
    calls = []
    async def handle(request):
        calls.append(request.url)
        if failure == 'timeout':
            await asyncio.sleep(0.5)
        if failure == 'large':
            return httpx.Response(200, content=b'x' * (600 * 1024))
        if failure == 'redirect':
            return httpx.Response(301, headers={'Location': 'https://example.com/not-allowed'})
        if failure == 'rate_limit':
            return httpx.Response(429, text=KEY)
        if failure == 'ceiling':
            return httpx.Response(200, json={**RECEIPT, 'billing': {'asset': 'USD', 'reserved_microunits':'1001','settled_microunits':'1001'}})
        if failure == 'missing_cost':
            return httpx.Response(200, json={**RECEIPT, 'billing': {}})
        return httpx.Response(200, content=b'not JSON')

    with client(handle, k1kn_timeout=0.05, **K1KN_CONFIG) as api:
        response = api.post(K1KN_ROUTE, headers=GW_AUTH, json=PAYLOAD)
        code = 'k1kn_ceiling_violation' if failure == 'ceiling' else 'k1kn_unconfirmed'
        assert response.status_code == 502 and response.json()['error']['code'] == code
        assert len(calls) == 1 and KEY not in response.text and 'source' not in response.json()
