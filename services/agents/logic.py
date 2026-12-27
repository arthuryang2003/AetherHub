"""Pure, deterministic recommendation, copy and metadata-to-draft helpers."""
from __future__ import annotations

import json
import re
from typing import Any, Optional

GITHUB_PATTERN = re.compile(
    r"https://github\.com/([A-Za-z0-9](?:[A-Za-z0-9-]{0,37}[A-Za-z0-9])?)/([A-Za-z0-9_.-]{1,104})/?",
    re.ASCII | re.IGNORECASE,
)
ALLOWED_LICENSES = frozenset({"MIT", "Apache-2.0", "BSD-2-Clause", "BSD-3-Clause", "ISC", "0BSD", "Zlib"})
CATALOG = (
    {"id": "digital-human", "name": "数字人直播工作台", "kind": "live"},
    {"id": "copywriter", "name": "商品文案助手", "kind": "copy"},
    {"id": "csv-insights", "name": "CSV 数据体检", "kind": "offline"},
    {"id": "knowledge-digest", "name": "资料片段检索", "kind": "offline"},
)
LIVE_TERMS = ("直播", "数字人", "推流", "虚拟主播", "带货", "主播", "livestream", "stream", "avatar")
COPY_TERMS = ("文案", "脚本", "话术", "标题", "卖点", "海报", "详情页", "种草", "copy", "script")
COPY_ONLY_TERMS = ("只写", "只要文案", "只生成", "不直播", "不推流", "仅文案", "仅脚本")
CSV_TERMS = ("csv", "数据体检", "表格统计", "检查表格", "重复行", "缺失值")
KNOWLEDGE_TERMS = ("知识库", "资料检索", "查手册", "查资料", "原文", "知识检索")


def github_path(value: str) -> str:
    match = GITHUB_PATTERN.fullmatch(value.strip())
    if not match:
        raise ValueError("expected a public GitHub repository URL")
    owner, repo = match.groups()
    if repo.lower().endswith(".git"):
        repo = repo[:-4]
    if not 1 <= len(repo) <= 100 or repo in {".", ".."}:
        raise ValueError("invalid repository name")
    return f"{owner}/{repo}"


def canonical_path(value: Any) -> Optional[str]:
    if not isinstance(value, str):
        return None
    try:
        return github_path(value)
    except ValueError:
        return None


def clean_text(text: str) -> str:
    return "".join(c for c in text if (ord(c) >= 32 and ord(c) != 127) or c in "\n\t").strip()


def generic_copy(product: str, prompt: str) -> str:
    product = clean_text(product) or "这款商品"
    prompt = clean_text(prompt)
    if any(term in prompt for term in ("直播", "口播", "话术", "脚本")):
        return (
            f"开场｜大家好，接下来一起了解{product}。\n"
            "介绍｜先展示商品，再讲清一个已核实的特点，以及适用场景。\n"
            "互动｜你们最关心哪个细节？欢迎留言。\n"
            "收尾｜规格、价格与购买须知请以商品页面为准。"
        )
    if any(term in prompt for term in ("标题", "主图")):
        return f"标题草稿｜了解{product}：看看是否适合你的需要"
    return (
        f"认识{product}\n"
        "想判断它是否适合你？可以先了解使用场景，再核对商品页面上的规格、价格与服务说明。\n"
        "发布前请补充已验证的卖点、实际适用范围和能提供的选购信息。"
    )


def recommend(query: str, catalog: list[dict]) -> dict:
    supported = {item["id"] for item in CATALOG}
    entries = {entry["id"]: entry for entry in catalog if entry["id"] in supported}
    query = clean_text(query)
    low = query.lower()
    live = sum(term in low for term in LIVE_TERMS)
    copy = sum(term in low for term in COPY_TERMS)
    if any(term in low for term in COPY_ONLY_TERMS):
        preferred = "copywriter"
    elif any(term in low for term in ("数字人", "推流", "虚拟主播", "开播", "试播")) or live > copy:
        preferred = "digital-human"
    elif any(term in low for term in CSV_TERMS):
        preferred = "csv-insights"
    elif any(term in low for term in KNOWLEDGE_TERMS):
        preferred = "knowledge-digest"
    else:
        preferred = "copywriter"
    if not entries:
        raise ValueError("no matching catalog app")
    app_id = preferred if preferred in entries else next(iter(entries))
    return recommendation_draft(query, entries[app_id], app_id == preferred and bool(live or copy))


def recommend_visible(query: str, catalog: list[dict]) -> dict:
    query = clean_text(query)
    low = query.lower()
    live = sum(term in low for term in LIVE_TERMS + ("播报", "开播", "试播"))
    copy = sum(term in low for term in COPY_TERMS + ("商品介绍", "推广", "product description"))
    if any(term in low for term in COPY_ONLY_TERMS):
        live, copy = 0, max(1, copy)
    scores = {
        "livetalking": live,
        "copywriter": copy,
        "csv-insights": sum(term in low for term in CSV_TERMS),
        "knowledge-digest": sum(term in low for term in KNOWLEDGE_TERMS),
    }
    entries = {entry["id"]: entry for entry in catalog if scores.get(entry["id"], 0) > 0}
    ranked = sorted(entries, key=lambda app_id: (-scores[app_id], app_id))[:3]
    candidates = []
    for app_id in ranked:
        draft = recommendation_draft(query, entries[app_id], True)
        del draft["prefill"]["name"]
        candidates.append(draft)
    match = "none"
    if len(candidates) == 1:
        match = "exact"
    elif candidates:
        match = "choices"
    return {"match": match, "candidates": candidates}


def recommendation_draft(query: str, entry: dict, is_match: bool) -> dict:
    app_id = entry["id"]
    if app_id in {"csv-insights", "knowledge-digest"}:
        reason = {
            "csv-insights": "粘贴 CSV 后检查缺失和重复行，并统计数值列；不会发给外部模型。",
            "knowledge-digest": "按关键词检索本次粘贴的原文，并返回可核对的行号；不生成无出处的答案。",
        }[app_id]
        name = entry["name"]
        return {"app_id": app_id, "reason": reason, "prefill": {"name": name, "product": name if app_id == "csv-insights" else "", "script": ""}}
    named_product = re.search(r"(?:商品(?:名称)?|产品(?:名称)?)\s*[:：]\s*([^\n，。；;！？!?、]{1,80})", query)
    quoted_product = re.search(r"[「“『《]([^\n」”』》]{1,50})[」”』》]", query)
    selling_product = re.search(r"(?:想卖|直播卖|售卖|带货卖)\s*([^\n，。；;！？!?、]{1,50})", query)
    described_product = re.search(r"(?:给|为|介绍|卖)([^\n，。；;！？!?、]{1,45}?)(?:写|生成|做|准备|开一场|开场)(?:一段|一套|一个)?(?:直播|文案|带货|口播|种草|话术|详情页|标题|脚本)", query)
    source = named_product or quoted_product or selling_product or described_product
    product = source.group(1).strip() if source else ""
    live_pick = app_id in {"digital-human", "livetalking"}
    reason = (
        "适合数字人带货和直播演练，可先模拟试播；真实运行仍需在平台确认授权与预算。"
        if live_pick else "适合生成商品标题、卖点和口播草稿，不会开启直播或调用外部账号。"
    )
    if app_id == "livetalking":
        reason = "适合用自己的设备进行数字人播报或试播。"
    if not is_match:
        reason = "目前未识别到明确的上架应用需求；先提供一个可查看的选项。" + reason
    fallback_name = "数字人直播工作台" if live_pick else "商品文案助手"
    return {
        "app_id": app_id,
        "reason": reason,
        "prefill": {
            "name": f"{product[:35]}{'直播间' if live_pick else '文案'}" if product else fallback_name,
            "product": product,
            "script": generic_copy(product, "直播脚本" if live_pick else query) if product else "",
        },
    }


def yaml_string(value: str) -> str:
    # JSON quoted strings are safe YAML scalars; no interpolated YAML syntax.
    return json.dumps(value, ensure_ascii=True)


def drafts(path: str, license_id: str, language: str) -> tuple[str, str]:
    owner, repo = path.split("/")
    identifier = re.sub(r"[^a-z0-9-]+", "-", f"{owner}-{repo}".lower()).strip("-")[:55].rstrip("-") or "repo"
    manifest = (
        "# 草案：固定源代码提交与镜像摘要后再提交审核。\n"
        "apiVersion: aethermesh.io/v1\nkind: AgentApp\nmetadata:\n"
        f"  appId: {yaml_string(identifier)}\n  version: \"0.0.0-draft\"\n"
        f"  name: {yaml_string(repo)}\n  sourceRepo: {yaml_string(f'https://github.com/{path}')}\n"
        f"  license: {yaml_string(license_id)}\n  isSubstantiveFork: false\n"
        "ui:\n  mode: standard_form\n  entryPath: \"/\"\n  supportsBackgroundRun: false\n"
        "runtime:\n  image: \"\" # 待平台签名镜像摘要\n  boxCompatible: false\n"
        "  resources:\n    cpu: \"1\"\n    memory: \"512Mi\"\n"
        "  networkEgressAllowlist: []\n"
        "capabilities:\n  models: []\n  platformTools: []\n  userExternalOAuth: []\n"
        "billing:\n  mode: pay_as_you_go\n  pricingTier: \"\" # 由平台审核配置\n"
    )
    base, step = {
        "Python": ("python:3.12-slim", "确认依赖锁文件后，安装经审核的 Python 依赖。"),
        "JavaScript": ("node:22-bookworm-slim", "确认锁文件并审查 npm 生命周期脚本后再安装依赖。"),
        "TypeScript": ("node:22-bookworm-slim", "确认锁文件、构建命令并审查 npm 生命周期脚本。"),
        "Go": ("golang:1.24-bookworm", "固定 Go 模块与构建目标；在评审后加入多阶段构建。"),
    }.get(language, ("scratch", "确认运行语言、版本和最小基础镜像。"))
    dockerfile = (
        "# 仅供人工适配的草案：不会构建、启动或发布。\n"
        f"# 候选基础镜像（审核并固定摘要后采用）：{base}\n"
        f"# TODO: {step}\n"
        "# TODO: 固定源码提交；使用最小权限用户和只读文件系统。\n"
        "# TODO: 仅在运行时读取 AETHER_GATEWAY_URL / AETHER_GATEWAY_KEY；禁止写入镜像。\n"
        "# TODO: 持久数据只写入平台分配的 INSTANCE_DATA_DIR。\n"
        "# TODO: 实现启动、状态查询和急停生命周期接口。\n"
        "# 这里故意不启用构建步骤、源码复制或入口命令。\n"
        "FROM scratch\n"
    )
    return manifest, dockerfile


def metadata_draft(metadata: dict, requested_path: str, known_sources: list[str]) -> dict:
    path = canonical_path(metadata.get("html_url")) or requested_path
    comparisons = {path.lower(), requested_path.lower()}
    for k in ("parent", "source"):
        row = metadata.get(k)
        candidate = canonical_path(row.get("html_url")) if isinstance(row, dict) else None
        if candidate:
            comparisons.add(candidate.lower())
    known = {p.lower() for value in known_sources if (p := canonical_path(value))}
    duplicate = not comparisons.isdisjoint(known)
    license_row = metadata.get("license")
    spdx = license_row.get("spdx_id") if isinstance(license_row, dict) else None
    if not isinstance(spdx, str) or not re.fullmatch(r"[A-Za-z0-9.-]{1,64}", spdx) or spdx == "NOASSERTION":
        spdx = "UNKNOWN"
    language = metadata.get("language")
    language = language if isinstance(language, str) else ""
    public = metadata.get("private") is False and metadata.get("visibility", "public") == "public"
    maintained = not metadata.get("archived", False) and not metadata.get("disabled", False)
    warnings = ["只读取 GitHub 仓库元数据；未克隆或执行源码，未构建、试跑或发布。"]
    if spdx == "UNKNOWN":
        warnings.append("未识别到明确的 SPDX 协议；提交前须核对许可证原文及依赖许可。")
    elif spdx not in ALLOWED_LICENSES:
        warnings.append("许可证不在当前自动放行清单内；不等于禁止商用，需人工复核。")
    if duplicate:
        warnings.append("发现目录中已有同源仓库；如有实质性二次开发，需提交改造说明并人工复核。")
    elif metadata.get("fork") is True:
        warnings.append("此仓库是 fork；仍需人工核验源仓库和改造说明。")
    if not public:
        warnings.append("仅接受可公开访问的 GitHub 仓库。")
    if not maintained:
        warnings.append("仓库已归档或停用，需人工核验可维护性。")
    warnings.append("资源、外网权限、硬编码凭据与双租户隔离均未验证；草案不能用于发布。")
    agent_yaml, dockerfile = drafts(path, spdx, language)
    return {
        "repo_url": f"https://github.com/{path}", "license": spdx, "allowed": public and maintained and spdx in ALLOWED_LICENSES and not duplicate,
        "duplicate": duplicate, "warnings": warnings, "agent_yaml": agent_yaml, "dockerfile": dockerfile, "status": "draft",
    }
