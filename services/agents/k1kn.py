"""Private native K1KN adapter; caller owns durable holds and dispatch state."""
from __future__ import annotations

import json
import re
from typing import Any

import httpx

from upstream import K1KN_VERSION, UpstreamError, request_json

NATIVE = "https://api.k1kn.com/v1/responses"
COMPAT = "https://api.k1kn.com/openai/v1"
POINTS_PER_CALL = 7
MAX_OUTPUT_TOKENS = 256
ID_PATTERN = re.compile(r"[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}")
MICRO_PATTERN = re.compile(r"[0-9]{1,15}")


def integer_micros(raw: Any) -> int:
    if not isinstance(raw, str) or not MICRO_PATTERN.fullmatch(raw):
        raise UpstreamError("unconfirmed")
    return int(raw)


async def complete_native(client: httpx.AsyncClient, *, key: str, model: str, timeout: float, request_id: str, product: str,
                          prompt: str, cost_limit: int) -> dict:
    data = await request_json(
        client, "POST", NATIVE, timeout,
        headers={"Authorization": f"Bearer {key}", "K1KN-API-Version": K1KN_VERSION, "Idempotency-Key": request_id},
        json={
            "model": model,
            "input": "请按用户提供的事实生成简短中文电商文案；不要虚构卖点。素材如下：\n" + json.dumps({"product": product, "prompt": prompt}, ensure_ascii=False),
            "max_output_tokens": MAX_OUTPUT_TOKENS,
            "stream": False,
        },
    )
    if not isinstance(data, dict) or data.get("status") != "completed":
        raise UpstreamError("unconfirmed")
    external_id, text, bill = data.get("id"), data.get("output_text"), data.get("billing")
    if not isinstance(external_id, str) or not ID_PATTERN.fullmatch(external_id) or key in external_id or not isinstance(text, str) or not text.strip() or len(text) > 3600:
        raise UpstreamError("unconfirmed")
    if not isinstance(bill, dict) or bill.get("asset") != "USD":
        raise UpstreamError("unconfirmed")
    reserve, settled = integer_micros(bill.get("reserved_microunits")), integer_micros(bill.get("settled_microunits"))
    if not 0 <= settled <= reserve <= cost_limit:
        raise UpstreamError("outside_project_ceiling")
    return {"text": text, "source": "k1kn", "request_id": request_id, "upstream_request_id": external_id,
            "currency": "USD", "reserved_microunits": reserve, "cost_microunits": settled}
