# AetherHub｜私有预览接口与嵌入协议

浏览器通过主站同源代理调用 Core 的 `/api`。目录和能力发现允许匿名读取；其他租户接口只从验证后的服务端会话派生租户，不接受客户端指定租户。错误返回 `{error:{code,message}}`，列表使用 `items`。时间为 RFC3339，ID 为不透明字符串。[OpenAPI](openapi.yaml) 描述浏览器协议。

- SSH 环回默认 Cookie 模式：同源写请求须匹配配置来源（如请求提供 Origin），会话 `aether_session` 为 host-only、HttpOnly、SameSite=Lax；配置不同主机名的 HTTPS 私有 Cookie 部署则使用 `__Host-aetherhub_session`（Secure、Path=/、无 Domain）。拒绝重复会话 Cookie。Cookie 不按端口隔离，不得把 Cookie 模式用于共享主机 IP 的独立端口公开入口。
- 独立公开端口通过之后的发布审核才可启用 `CORE_AUTH_MODE=public-bearer`。此模式只接受 `Authorization: Bearer <session_token>`，不接受 Cookie 或 URL 参数，也不发送 Set-Cookie。令牌仅由登录返回，15 分钟绝对有效期，可用注销撤销；页面只存内存，刷新需重新登录。写请求必须带唯一且与配置完全匹配的 HTTPS Origin；读取允许省略 Origin，但如提供必须唯一且精确匹配。SSE 使用支持 Authorization 请求头的 `fetch`；浏览器不把令牌放进 URL。

**计量单位：** `unit:"points"` 为预览非货币整数点数，不是现金、人民币分或可充值余额。新客户端使用 `*_points`；历史版本接口保留部分 `*_cents` 数值别名，仅为兼容。

| 方法与路径（加 `/api`） | 请求及响应摘要 |
|---|---|
| GET /capabilities | 匿名；`{demo_accounts_enabled,auth_mode}`，模式为 `cookie` 或 `public-bearer` |
| POST /session | `{username,password}` → 会话视图。Cookie 模式设置 Cookie；Bearer 模式另返回 `session_token,expires_at`、不设置 Cookie。私有身份登录限流返回 429 |
| GET /session / DELETE /session | 读取 `{tenant_id,display_name,balance_points,available_points,unit,demo}`（不回显令牌） / 撤销当前会话，204 |
| GET /apps / GET /apps/{id} / GET /apps/{id}/versions | 匿名；应用 `id,name,description,version,permissions,kind,category,platform_fee_points,price_points_per_minute,minimum_budget_points,copy_fee_points?`；详情是对象，列表及版本用 `items` |
| GET, POST /instances | 创建 `{app_id,name,config:{product,script}}` → `{id,app_id,version,name,config,created_at,updated_at}` |
| GET, PATCH, DELETE /instances/{id} | 读取、修改实例 `{name?,config?}`；无活跃任务时允许删除 |
| GET, POST /runs | 创建 `{instance_id,budget_points,permissions,mode}` 并发 `Idempotency-Key`；冲突复用返回 409、同内容复用返回 200、创建返回 201 |
| GET /runs/{id} | `{id,instance_id,app_id,version,mode,status,budget_points,spent_points,unit,permissions,created_at,updated_at,stop_requested_at?,released_at?,provider_model?,result?,error?}`，结果 `{text,source}` |
| POST /runs/{id}/stop | 幂等请求停止，返回任务；`STOPPING` 或 `RECONCILING` 均不代表资源释放或费用结清 |
| GET /runs/{id}/events | SSE `event: snapshot`，`data` 为任务 JSON；支持重连及心跳 |
| GET /runs/{id}/logs | `{items:[{at,message}]}` |
| GET /ledger | `{items:[{run_id,type,amount_points,unit,at}]}`；类型 `credit,freeze,charge,release`，初始赠送点没有任务 ID |
| GET /payment/providers | `{items:[{id,available,reason}]}`；`wechat_pay`、`alipay`、`usdc` 全部禁用 |
| GET /runtime | `{live_available,first_party_live_trial_available,gpu_trial_available,gpu_job_available,k1kn_available,k1kn_model,hopsapi_available,hopsapi_model}`；能力配置不等于上游连通性已验证 |
| GET, POST /gpu/jobs / GET /gpu/jobs/{id} / POST /gpu/jobs/{id}/stop | 仅指定操作员无费用固定 GPU 验收，默认关闭；完整的浏览器与独立 Worker 协议见 [GPU 验收契约](gpu-lifecycle.md) |
| POST /assist/recommend | `{query}` → `{app_id,reason,prefill:{name,product,script}}`；推荐不会启动任务 |
| POST /assist/analyze | `{repo_url}` → `{repo_url,license,allowed,duplicate,warnings,agent_yaml,dockerfile,status:"draft"}`；只读初筛，不构建或发布 |
| POST /assist/script | `{product,prompt}` → `{text,source:"template"}`；仅独立模板预览，后台任务结果从 `/runs/{id}` 读取 |
| POST /runs/{id}/media/{action} | `offer` `{sdp,type:"offer"}` → `{sdp,type:"answer"}`；`speak` `{text}`、`interrupt` `{}`；转发前及返回结果前核验租户、权限与任务状态 |
| GET /runs/{id}/media/ice | 非所属租户 404；已授权读取的任务返回 503，不签发 ICE 凭据；工作站试用使用独立 NDJSON，不是 WebRTC。见 [LiveTalking 契约](livetalking-trial.md) |

通用 AI 对话、邀请注册、钱包与兑换的独立协议见 [Chat / Wallet](chat-wallet.md)，不会改变原有账本或暂停已存在的任务。出站自有节点的配对、下载、固定 CPU 任务协议见 [Nodes](nodes.md)，默认关闭，不开启 GPU。

### 任务模式与来源

- `copy`：`copywriter`（`template`）以及 `csv-insights` / `knowledge-digest`（`offline`）；授权列表为空，默认不上传数据给外部供应商。`config.product` 是标题或查询，`config.script` 是提示词或要处理的 CSV / 文本。成功为 3 赠送点；输入错误或离线失败不扣点。
- `demo`：数字人预览工作台的模拟计量任务。无需创建任务的浏览器预演完全免费，不产生流水。
- `live-trial`：默认关闭；隔离操作员可明确同意本机工作站真实试用。仅限 `digital-human`、`permissions:["media"]` 与 `budget_points:0`，单槽位、无商户账本变化或模拟回退；创建后使用独立 `/live-trial` 流媒体协议。关闭时 503 `first_party_live_trial_unavailable`。免费演示不调用任务 API；详见 [LiveTalking 契约](livetalking-trial.md)。
- `live`：数字人媒体模式，显式授权 `media`；运行时未配置时拒绝。当前费率 30 点/分钟，最低冻结 18 点含 30 秒回收预留。信令成功不代表音视频已播放。
- `hopsapi` / `k1kn`：仅 `copywriter`，要求 `permissions:["model"]`、显式选择和操作者单独配置的模型；最小冻结 8 点，成功消耗 7 赠送点，`result.source` 等于所选服务。缺配置分别返回 503 `hopsapi_unavailable` / `k1kn_unavailable`。仅发送本任务输入，最多派发一次且不重试、不回退；不明确回执保留预占待对账。点数、token 和远端实际采购支出是不同数据。公网 Hops 另需经核验的指定操作员、两环境单所有权及 UTC 日切闸门；此前启动的 API/Worker 不会因跨过午夜自动开放。

状态为 `PENDING`、`PREPARING`、`RUNNING`、`STOPPING`、`STOPPED`、`SUCCEEDED`、`FAILED`、`RECONCILING`。已结算任务的冻结额等于实际扣减加退余。

## 内部调用与窗口消息

Core 访问固定助手地址 `/recommend`、`/analyze`、`/script`、`/workflow`；`/workflow` 接收 `{app_id,product,prompt}`。Studio 内部服务使用 `X-Runtime-Secret`，提供 `GET /internal/runtime` 与 `POST /internal/runs/{id}/{offer,speak,interrupt,stop}`。停止返回 `{released,released_at?}`，时间仅表示可证实的回收时间。Core 不向内部和外部服务转发浏览器 Cookie，也不接收客户端提供的服务地址。

iframe 固定来源，沙箱仅允许 `allow-scripts allow-same-origin`，媒体允许 `autoplay`。双方校验 `event.origin`、`event.source` 及通道 `aether-studio-v1`。

| 方向 | 消息与处理 |
|---|---|
| 控制台 → 父页 | `ready`；`request` 含 `id,run_id,action,payload`，仅接受当前实时任务的 `offer/speak/interrupt` |
| 父页 → 控制台 | `state` 含 `mode,active,script,run_id?`，模式为 `preview/demo/live`；`response` 含 `id,ok,data?,error?` |

预演可无任务号；停止发送 `active:false`，切换任务必须关闭旧连接。父页拥有预算与停止控制；子页不持有主站 Cookie 或运行凭据。部署与回收限制参见[核心服务](../services/core/README.md)；未启用的真实 GPU 接入验收见 [GPU 任务接入契约](gpu-lifecycle.md)。
