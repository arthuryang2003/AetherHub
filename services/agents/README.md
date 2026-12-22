# AetherHub｜内部辅助服务

## 本地原型的验证范围

Python 3.9+ 与 FastAPI 提供推荐、话术模板和公开仓库初筛。仅允许 Core 通过内网访问，无钱包、调度或发布权限。

## 完整平台架构扩展方向

只推荐一款已发布应用和可编辑草稿。诊断仅向内部人员开放，按提交只读分析依赖、GPU、权限与调用位置；不得执行仓库脚本。草案经人工确认再交隔离构建服务，双商户验证及人工审核均通过后才可发布。生产推理走任务网关。

## 本地运行

从本目录创建环境并安装依赖：

```powershell
python -m venv .venv
.\.venv\Scripts\python.exe -m pip install -r requirements-dev.txt
$env:RUNTIME_SECRET = '<与 Core 使用的本地内部密钥相同>'
.\.venv\Scripts\python.exe -m uvicorn app:app --host 127.0.0.1 --port 8100 --no-access-log
```

用 `python -m pytest -q` 在同一环境运行测试。GitHub/K1KN HTTP 测试均用模拟传输，不需要实际凭据。容器镜像启动时监听容器内部 8100，不向宿主或公网发布端口；主机部署优先绑定环回。不要在客户端、镜像、仓库或日志中保存密钥。

| 路由 | 用途 |
| --- | --- |
| `GET /healthz` | 最小健康探针，不查询外部服务或披露配置 |
| `POST /recommend` | Core 可传可信目录；基于中文需求推荐一个应用并预填，不启动或授权 |
| `POST /script` | 本地商品文案/直播话术草稿，始终返回 `source: template`，不会转发模型 |
| `POST /workflow` | `csv-insights` 检查 CSV 数据并计算统计；`knowledge-digest` 从文本摘录并列出原文行号。无出站请求，返回 `source: offline` |
| `POST /internal/k1kn/complete` | 仅内部网关的 K1KN 原生适配器；当前预览不调度此路由 |
| `POST /analyze` | 只读 GitHub 公共仓库元数据；许可初筛、与 Core 提供的同源记录对比，提供 `agent.yaml` 和无构建/启动指令的 Dockerfile 适配草案 |

除专用 K1KN 路由外，所有 POST 都必须用 Core 的 `X-Runtime-Secret` 验证。K1KN 路由使用独立网关密钥；未授权的浏览器调用会被拒绝。不接受任意来源或重定向，不读取私有仓库，不执行源码。 `GITHUB_TOKEN` 可选，仅供 GitHub API 使用，建议匿名调用或最小权限只读凭据。`AGENT_GITHUB_TIMEOUT` 默认 4 秒，`AGENT_K1KN_TIMEOUT` 默认 5 秒（内部截止时间，网络代理应由部署方受控配置）。

## K1KN 与计费边界

- 默认不调用模型。响应 `source: template` 明确区分本地草稿和模型输出。
- K1KN 使用固定原生端点 `https://api.k1kn.com/v1/responses`，原生响应携带采购金额（USD 微单位）；OpenAI 兼容根地址 `https://api.k1kn.com/openai/v1` 不用于这条原生成本链路。原生适配器要求平台网关传稳定的 `request_id`，同时设置幂等头、非流式、输出上限、硬截止时间并拒绝重定向。普通助手密钥无权调用。禁止使用管理凭据。
- 预览不接通 K1KN。以后接通前，应以专用 Relay Project 证明服务端采购上限与路由策略，且由 Go 网关原子预占、持久记录调用、撤权和核销后才转发。适配器要求独立 `K1KN_GATEWAY_SECRET`、`K1KN_API_KEY`、`K1KN_MODEL` 和校验上限 `K1KN_MAX_USD_MICROUNITS`；该数值只校验回执，不代替供应方限额，也不能撤回已发生的采购成本。不明结果绝不回退成模板或自动重试。HopsAPI 是预览的独立 Go 适配器；不通过本服务调用。
- GitHub 的 SPDX 元数据只能初筛，不能替代许可原文、依赖、提交版本、资源、隔离和安全检查。`allowed` 仅表示初筛通过，不构成上架批准。重复源仓库及例外需由平台审核。
