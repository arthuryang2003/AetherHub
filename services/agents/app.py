"""Private API for the AetherHub payment-free recommendation and draft tools."""
from __future__ import annotations

import re
from contextlib import asynccontextmanager
from hmac import compare_digest
from typing import Annotated, Literal, Optional

import httpx
from fastapi import FastAPI, Request
from fastapi.exceptions import RequestValidationError
from fastapi.responses import JSONResponse
from pydantic import BaseModel, ConfigDict, Field, StringConstraints
from starlette.exceptions import HTTPException

from logic import CATALOG, clean_text, generic_copy, github_path, metadata_draft, recommend, recommend_visible
from k1kn import POINTS_PER_CALL, complete_native
from upstream import Settings, UpstreamError, github_repository
from workflows import WORKFLOWS

MAX_BODY_BYTES = 32 * 1024
K1KN_ENDPOINT = "/internal/k1kn/complete"
ENDPOINTS = {"/recommend", "/analyze", "/script", "/workflow", K1KN_ENDPOINT}
SUSPECT_TOKEN = re.compile(r"(?i)\b(?:sk-[A-Za-z0-9_-]{12,}|gh[pousr]_[A-Za-z0-9_]{12,}|github_pat_[A-Za-z0-9_]{12,}|bearer\s+[A-Za-z0-9._~+/-]{12,})")


class InputModel(BaseModel):
    model_config = ConfigDict(extra="forbid", hide_input_in_errors=True)


class CatalogEntry(BaseModel):
    model_config = ConfigDict(extra="ignore", hide_input_in_errors=True)
    id: str = Field(min_length=1, max_length=64)
    name: str = Field(min_length=1, max_length=120)
    kind: Literal["live", "copy", "offline"]


class RecommendInput(InputModel):
    query: Annotated[str, StringConstraints(strip_whitespace=True, min_length=1, max_length=1000)]
    catalog: Optional[list[CatalogEntry]] = Field(default=None, max_length=50)
    response_format: Literal["legacy", "candidates"] = "legacy"


class AnalyzeInput(InputModel):
    repo_url: Annotated[str, StringConstraints(strip_whitespace=True, min_length=1, max_length=220)]
    known_sources: Optional[list[Annotated[str, StringConstraints(max_length=220)]]] = Field(default=None, max_length=100)


class ScriptInput(InputModel):
    product: Annotated[str, StringConstraints(strip_whitespace=True, min_length=1, max_length=120)]
    prompt: Annotated[str, StringConstraints(strip_whitespace=True, max_length=1500)] = ""
    run_id: Optional[Annotated[str, StringConstraints(pattern=r"^[A-Za-z0-9_-]{1,128}$")]] = None


class K1KNInput(InputModel):
    run_id: Annotated[str, StringConstraints(pattern=r"^[A-Za-z0-9_-]{1,100}$")]
    request_id: Annotated[str, StringConstraints(pattern=r"^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$")]
    product: Annotated[str, StringConstraints(strip_whitespace=True, min_length=1, max_length=120)]
    prompt: Annotated[str, StringConstraints(strip_whitespace=True, max_length=1000)] = ""
    authorized_points: int = Field(strict=True, ge=POINTS_PER_CALL, le=POINTS_PER_CALL)


class WorkflowInput(InputModel):
    app_id: Literal["csv-insights", "knowledge-digest"]
    product: Annotated[str, StringConstraints(strip_whitespace=True, min_length=1, max_length=120)]
    prompt: Annotated[str, StringConstraints(min_length=1, max_length=12000)]


def error(status: int, code: str, message: str) -> JSONResponse:
    return JSONResponse({"error": {"code": code, "message": message}}, status_code=status, headers={"Cache-Control": "no-store"})


class PrivateRequests:
    """Enforce authentication before parsing; cap chunked and fixed-size requests."""

    def __init__(self, app, secret: str, k1kn_gateway_secret: str):
        self.app = app
        self.secret = secret.encode("utf-8")
        self.k1kn_gateway_secret = k1kn_gateway_secret.encode("utf-8")

    async def __call__(self, scope, receive, send):
        if scope["type"] != "http" or scope["path"] not in ENDPOINTS:
            await self.app(scope, receive, send)
            return
        headers = scope.get("headers", [])
        credentials = [value for key, value in headers if key.lower() == b"x-runtime-secret"]
        expected = self.k1kn_gateway_secret if scope["path"] == K1KN_ENDPOINT else self.secret
        browser = any(key.lower() in (b"origin", b"sec-fetch-site") for key, _ in headers)
        if browser or not expected or len(credentials) != 1 or not compare_digest(expected, credentials[0]):
            await error(401, "unauthorized", "仅允许平台内部服务调用。")(scope, receive, send)
            return
        if scope["method"] != "POST":
            await self.app(scope, receive, send)
            return
        body = bytearray()
        while True:
            event = await receive()
            if event["type"] != "http.request":
                return
            body.extend(event.get("body", b""))
            if len(body) > MAX_BODY_BYTES:
                await error(413, "request_too_large", "请求内容过长。")(scope, receive, send)
                return
            if not event.get("more_body", False):
                break

        async def sanitized_receive():
            return {"type": "http.request", "body": bytes(body), "more_body": False}

        async def no_cache_send(message):
            if message["type"] == "http.response.start":
                headers = list(message.get("headers", []))
                if not any(key == b"cache-control" for key, _ in headers):
                    headers.append((b"cache-control", b"no-store"))
                message = {**message, "headers": headers}
            await send(message)

        await self.app(scope, sanitized_receive, no_cache_send)


def redact(text: str, settings: Settings) -> str:
    for secret in (settings.internal_secret, settings.k1kn_gateway_secret, settings.k1kn_key, settings.github_token):
        if secret:
            text = text.replace(secret, "[已隐藏]")
    return SUSPECT_TOKEN.sub("[已隐藏]", clean_text(text))


def create_app(settings: Optional[Settings] = None, transport: Optional[httpx.AsyncBaseTransport] = None) -> FastAPI:
    config = settings if settings is not None else Settings.from_env()

    @asynccontextmanager
    async def lifespan(service: FastAPI):
        async with httpx.AsyncClient(
            transport=transport,
            follow_redirects=False,
            limits=httpx.Limits(max_connections=12, max_keepalive_connections=6),
            headers={"Accept-Encoding": "identity", "User-Agent": "AetherHub-Assist/1.0"},
        ) as client:
            service.state.client = client
            yield

    service = FastAPI(title="AetherHub private assistants", docs_url=None, redoc_url=None, openapi_url=None, lifespan=lifespan)
    service.add_middleware(PrivateRequests, secret=config.internal_secret, k1kn_gateway_secret=config.k1kn_gateway_secret)

    @service.exception_handler(RequestValidationError)
    async def invalid_request(_: Request, exc: RequestValidationError):
        return error(422, "invalid_request", "请求字段缺失、格式不正确或超出长度限制。")

    @service.exception_handler(HTTPException)
    async def http_error(_: Request, exc: HTTPException):
        return error(exc.status_code, "not_found" if exc.status_code == 404 else "invalid_request", "接口不存在或请求不受支持。")

    @service.get("/healthz")
    async def health():
        return {"status": "ok"}

    @service.post("/recommend")
    async def recommendation(payload: RecommendInput):
        catalog = [entry.model_dump() for entry in payload.catalog] if payload.catalog is not None else list(CATALOG)
        query = redact(payload.query, config)
        if payload.response_format == "candidates":
            return recommend_visible(query, catalog if payload.catalog is not None else [])
        try:
            return recommend(query, catalog)
        except ValueError:
            return error(409, "catalog_unavailable", "当前目录中没有可推荐的应用。")

    @service.post("/script")
    async def script(payload: ScriptInput):
        product = redact(payload.product, config)
        prompt = redact(payload.prompt, config)
        return {"text": generic_copy(product, prompt), "source": "template"}

    @service.post(K1KN_ENDPOINT)
    async def k1kn_complete(payload: K1KNInput, request: Request):
        if not config.k1kn_enabled:
            return error(503, "k1kn_unavailable", "K1KN 未启用。")
        product, prompt = redact(payload.product, config), redact(payload.prompt, config)
        if not product or "[已隐藏]" in product + prompt or any(
            secret and (secret in payload.request_id or secret in payload.run_id)
            for secret in (config.internal_secret, config.k1kn_gateway_secret, config.k1kn_key, config.github_token)
        ):
            return error(422, "invalid_k1kn_input", "删除凭据和无效内容后再确认任务。")
        try:
            receipt = await complete_native(request.app.state.client, key=config.k1kn_key, model=config.k1kn_model,
                                            timeout=config.k1kn_timeout, request_id=payload.request_id, product=product,
                                            prompt=prompt, cost_limit=config.k1kn_cost_limit)
        except UpstreamError as exc:
            code = "k1kn_ceiling_violation" if exc.reason == "outside_project_ceiling" else "k1kn_unconfirmed"
            return error(502, code, "无法确认 K1KN 结果或结算；不要重复发送，需核对上游。")
        receipt["text"] = redact(receipt["text"], config)
        receipt["upstream_request_id"] = redact(receipt["upstream_request_id"], config)
        return receipt

    @service.post("/workflow")
    async def workflow(payload: WorkflowInput):
        # Keep original line boundaries and CSV escaping. Redact only the rendered result.
        try:
            text = WORKFLOWS[payload.app_id](clean_text(payload.product), payload.prompt)
        except ValueError as exc:
            return error(422, "invalid_workflow_input", str(exc))
        return {"text": redact(text, config), "source": "offline"}

    @service.post("/analyze")
    async def analyze(payload: AnalyzeInput, request: Request):
        try:
            path = github_path(payload.repo_url)
        except ValueError:
            return error(422, "invalid_repo_url", "仅接受 https://github.com/所有者/仓库 的 HTTPS 仓库地址。")
        try:
            metadata = await github_repository(request.app.state.client, config, path)
        except UpstreamError as exc:
            if exc.reason == "not_found":
                return error(404, "repo_not_found", "找不到公开的 GitHub 仓库。请核对链接。")
            if exc.reason == "rate_limited":
                return error(503, "github_rate_limited", "GitHub 暂时达到请求限制，请稍后重试。")
            if exc.reason == "timeout":
                return error(504, "github_timeout", "GitHub 查询超时；尚未生成分析草案。")
            return error(502, "github_unavailable", "暂时无法读取 GitHub 仓库元数据。")
        if metadata.get("private") is not False or metadata.get("visibility", "public") != "public":
            # Do not reveal private metadata potentially accessible to the optional service token.
            return error(404, "repo_not_found", "找不到公开的 GitHub 仓库。请核对链接。")
        return metadata_draft(metadata, path, payload.known_sources or [])

    return service


app = create_app()
