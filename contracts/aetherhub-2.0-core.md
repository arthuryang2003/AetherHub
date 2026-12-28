# AetherHub 2.0｜前端对接契约

工部尚书负责本契约、OpenAPI、Core 实现与定向测试。2.0 Core 提供邮箱认证、免费 CPU 应用、个人模型与平台模型。平台付费能力默认关闭，示例价格、限额与核实期为隔离测试口径。

## 本批接口

邮箱会话的 `GET /wallet` 对主管理员额外返回 `can_manage_admins:true`。主管理员和受委派的管理员都有 `can_issue_codes:true`。只有主管理员可调用 `GET /owner/email-admins` 获取 `{"admins":["alex@example.test"]}` 或向同一路径 POST `{"email":"alex@example.test","action":"grant"}`。用 `remove` 仅移除权限。两者成功均返回 200 和 `admin` 布尔值。未登录返回 401，权限不足返回 403，目标未注册、已撤销或为主管理员返回 409。普通账号的撤销接口禁止直接撤销管理员。

上海 IP 邀请内测的 `POST /auth/email/start` 允许在请求体中附带 `invite_code`。新用户在申请验证码前填写，预检成功后将邀请码保留在弹窗内，验码时再次提交。在其他开放注册的环境中仅在验码时检查邀请。IP 邀请模式省略或留空邀请时只向已绑定邮箱投递，所有地址得到相同的受理响应。

路径以 `/api` 为前缀。2.0 浏览器同源携带 `__Host-aetherhub_session` Cookie，写请求使用精确 HTTPS Origin。旧 `public-bearer` 仍按各路由的 Bearer 约定。错误体固定为 `{"error":{"code":"invite_required","message":"An invitation code is required to register"}}`，界面按 `code` 分支。

| 方法与路径 | 请求与响应 |
| --- | --- |
| GET /capabilities | 200 `{"auth_mode":"email-cookie","demo_accounts_enabled":false,"registration_available":false,"public_registration_available":true,"invite_required":true,"owned_gpu_available":false}`。`public_registration_available` 在此模式是邀请注册开关。 |
| POST /auth/email/start | `{"email":"alex@example.test"}` → 202 `{"challenge_id":"ech_0123456789abcdef0123456789abcdef0123456789abcdef","expires_in":600,"resend_after":60,"delivery":"accepted"}`。亦可返回 `delivery:"unknown"`，沿用挑战及冷却时间。 |
| POST /auth/email/verify | `{"email":"alex@example.test","challenge_id":"ech_0123456789abcdef0123456789abcdef0123456789abcdef","code":"012345","invite_code":"inv_0123456789abcdef0123456789abcdef0123456789abcdef"}` → 200，会话体另含 `new_account:true`，同时下发 Cookie。已有邮箱身份省略 `invite_code`，返回 `new_account:false`。 |
| GET /session、POST /session/refresh | 续期发送空请求体。200 `{"tenant_id":"tenant_example","display_name":"AetherHub User","balance_points":29,"available_points":29,"unit":"points","demo":false,"expires_at":"2027-01-02T08:00:00Z","precision":{"unit":"point_minor","scale":100,"balance_minor":2965,"available_minor":2965,"held_minor":0}}`。余额以 `precision` 为准，账号新注册的隔离样例为 30.00。 |
| DELETE /session | 204，旧 Cookie 随即失效。 |
| POST /instances | `{"app_id":"copywriter","name":"示例","config":{"product":"水杯","script":"轻便"}}` → 201，使用返回的 `id`。CSV 和知识检索分别使用 `csv-insights`、`knowledge-digest`，在 `product` 填分析目标或问题，在 `script` 填 CSV 或资料。 |
| POST /runs | 带 `Idempotency-Key: cpu-example-001`，`{"instance_id":"ins_example","budget_points":0,"permissions":[],"mode":"copy"}` → 201，运行对象含 `status:"PENDING",budget_points:0,spent_points:0,unit:"points"`。同样输入同键返回 200，结果或历史可能已更新。 |
| GET /runs/{id} | 200。成功样例关键字段 `{"id":"run_example","app_id":"copywriter","status":"SUCCEEDED","budget_points":0,"spent_points":0,"unit":"points","result":{"text":"轻便水杯，随身携带。","source":"template"}}`。丢失提交响应时，在邮箱会话用原头查 `GET /runs/by-idempotency-key`。 |
| GET /wallet | 200 `{"balance_points":0,"available_points":0,"held_points":0,"unit":"points","items":[],"can_issue_codes":false,"precision":{"unit":"point_minor","scale":100,"balance_minor":0,"available_minor":0,"held_minor":0},"items_minor":[]}`。旧 `*_points` 字段继续用整数积分。 |

普通 CPU 应用目录的 `platform_fee_points`、`minimum_budget_points`、`copy_fee_points` 均为 0。旧客户端提交合法正预算也会受理，新任务的有效预算始终是 0。运行模式仍为 `copy`，显式模型调用仍走各自的接口。旧 `budget_cents` 数字别名单位为整积分。两个预算字段同时传非零且不相等时返回 `budget_mismatch`。重放已有键须保留原请求预算值。

| 范围 | 状态与错误码 |
| --- | --- |
| 发码 | 400 `invalid_email`、`invalid_json`、`invalid_invite`。403 `origin_forbidden`、`source_forbidden`。429 `email_rate_limited`（读 `Retry-After`）。503 `email_unavailable`。关闭注册时仅为已绑定邮箱异步投递，两种邮箱统一响应。 |
| 验码 | 400 `invalid_code`、`code_expired`、`invite_required`、`invalid_invite`；403 `account_unavailable`；409 `challenge_used`。正确邮箱验证码遇到邀请问题时，可在期限及限流内使用原挑战补填。 |
| 会话 | 401 `unauthenticated` 时清理页面会话。跨账号资源为 404 `not_found`。 |
| 运行 | 400 `invalid_run`、`budget_mismatch`、`mode_mismatch`、`invalid_permissions`、`invalid_workflow_input`、`idempotency_key_required`；409 `idempotency_conflict`、`instance_in_use`、`version_unavailable`；邮箱环境无 CPU 工作流上游时 503 `workflow_unavailable`。 |

### 个人模型

1. `POST /model-services` 请求 `{"name":"我的 GPT","provider_kind":"openai","api_key":"example-key-only","enabled":true}`。201 投影含 `scope:"personal"`、`credential_configured:true`、`revision:1`、`models:[]`。三种预设为 `openai`、`gemini`、`hops`，均省略 `base_url`。密钥只写。允许出站及固定地址见[模型登记契约](model-services.md)。
2. `POST /model-services/{id}/models` 请求 `{"revision":1,"model":"gpt-example","name":"GPT","enabled":true}` → 201，返回服务的新修订及 `models:[{"id":"mm_…","model":"gpt-example","name":"GPT","enabled":true}]`。读取、改名、密钥替换、探测、启停及删除按[模型登记](model-services.md)。
3. `POST /model-inference` 请求 `{"purpose":"chat","model_service":{"scope":"personal","service_id":"ms_…","model_id":"mm_…","revision":2},"consent":true,"idempotency_key":"mi_…","messages":[{"role":"user","content":"你好"}]}` → 200 `{"text":"你好！","usage":{"input_tokens":12,"output_tokens":8,"total_tokens":20,"source":"provider_reported"},"wallet_points_charged":0}`。ID 和幂等键格式见[推理契约](model-inference.md)。个人来源可在零余额时调用。缺少可信用量时省略 `usage`。
4. `GET /model-inference/{key}` → 200 `{"status":"pending","wallet_points_charged":0}` 或 `confirmed` / `unknown`，可含 `usage`。正文只在原响应返回。配置变更、重复提交、未知结果均使用原键查询。

本批模型错误包括 400 `invalid_model_service_request`、`model_credential_required`、`model_consent_required`、`invalid_model_dispatch_key`，404 `not_found`，409 `model_revision_conflict`、`model_provider_origin_unapproved`、`model_dispatch_used`，429 `model_probe_limited`、`model_dispatch_limited`，502 `model_connection_failed`、`model_inference_outcome_unknown`，503 `model_transport_unavailable`、`model_inference_unavailable`、`model_credential_unavailable`、`model_dispatch_storage_unavailable`。版本冲突要重新读取服务并由用户核对选择。未知结果只轮询原回执。

## 平台管理员与只读目录

- 管理员沿用 `/platform/model-services` 登记、启停和修订协议。平台凭据只写、服务端加密，管理员身份单独配置和校验。普通用户访问管理路径得到 404。
- 新增 `PUT /platform/model-services/{id}/models/{model_id}/pricing`，同源管理员提交 `{"revision":2,"input_minor_per_1k":100,"output_minor_per_1k":300,"daily_request_limit":20,"daily_budget_minor":2000}`。200 `{"revision":3,"pricing":{"price_version":1,"unit":"point_minor","input_minor_per_1k":100,"output_minor_per_1k":300},"quota":{"daily_request_limit":20,"daily_budget_minor":2000}}`。每次价格或额度变更产生不可变的新版本并递增服务修订。版本从 1 起按模型递增，额度为每账号每模型 UTC 日限额。额度统计包含已受理请求，预算检查包含当日已结算用量和未解冻预留。未定价或未显式启用服务、模型、平台供给开关时，目录不展示该模型。
- 新增 `GET /platform/model-catalog`。登录用户可读，关闭时 200 `{"available":false,"items":[]}`。示例 `{"available":true,"items":[{"scope":"platform","service_id":"ms_…","model_id":"mm_…","revision":3,"provider_kind":"openai","name":"平台 GPT","pricing":{"price_version":1,"unit":"point_minor","input_minor_per_1k":100,"output_minor_per_1k":300},"quota":{"daily_request_limit":20,"daily_budget_minor":2000}}]}`。普通目录只投影可选模型，不包含密钥、凭据状态或管理员身份。个人列表的 `default` 始终只用于个人来源。
- 未接入时普通界面按平台不可用处理。平台目录返回可用后也须由用户选择来源，禁止收费回退或首次自动选中。

## 平台推理、授权与回执

沿用推理 POST，请求示例如下。授权 ID 与会话、来源、服务、模型、修订、价格版本和预算上限绑定。

```json
{
  "purpose": "chat",
  "conversation_id": "chat-example",
  "model_service": {"scope": "platform", "service_id": "ms_…", "model_id": "mm_…", "revision": 3},
  "consent": true,
  "authorization": {"id": "ma_…", "price_version": 1, "max_charge_minor": 600},
  "idempotency_key": "mi_…",
  "messages": [{"role": "user", "content": "你好"}]
}
```

先由用户确认，再用 `POST /model-inference/authorizations` 提交 `{"conversation_id":"chat-example","model_service":{"scope":"platform","service_id":"ms_…","model_id":"mm_…","revision":3},"consent":true,"price_version":1,"max_charge_minor":600}`，201 `{"id":"ma_…","expires_at":"2027-01-02T01:00:00Z"}`。个人来源可沿用逐次 `consent:true`，或使用同一路由省略 `price_version` 并提交 `max_charge_minor:0`。`conversation_id` 可为临时聊天生成的 1–128 字节 ASCII 标识，授权 ID 为服务端生成的 `ma_` 加 48 位小写十六进制，随 Cookie 会话失效，过期或切换选择需重新确认。每轮仍须使用不同的合法幂等键。首次受理原子绑定账号、租户、请求摘要、价格快照和冻结，同一有效键只受理一次；异内容复用返回冲突。应用调用模型时使用同一套来源、授权与结算契约。

200 平台成功示例

```json
{
  "text": "你好！",
  "usage": {"input_tokens": 2000, "output_tokens": 1000, "total_tokens": 3000, "source": "provider_reported"},
  "billing": {"scope": "platform", "status": "settled", "unit": "point_minor", "price_version": 1, "held_minor": 0, "charged_minor": 500}
}
```

旧 `wallet_points_charged` 继续只由个人作用域返回，值恒为 0。用户仅能读本人本租户的回执。已受理的未知结果用原键查询，示例 `{"status":"unknown","billing":{"scope":"platform","status":"pending_review","unit":"point_minor","price_version":1,"held_minor":600,"charged_minor":null}}`。平台需要可信用量才能结算。确认未执行或核实期限到而用量仍未知时释放暂冻，状态为 `released`、`held_minor:0`、`charged_minor:0`，保留审计。其他状态为 `pending`（已受理、未结算，`charged_minor:null`）或 `settled`；仅 `settled` 带可信用量。核实期限属于待批准运营配置。已发起请求沿用原价格快照，改价不追溯。

平台计费错误码如下。

| 状态 | 错误码和交互 |
| --- | --- |
| 400 | `invalid_model_price`、`invalid_model_quota`、`model_consent_required`。 |
| 403 | `model_authorization_required`，授权缺失、过期或不匹配，须重新确认。 |
| 409 | `model_revision_conflict`、`model_price_version_conflict` 时重读目录。`model_budget_too_low`、`insufficient_balance` 表示本次未外发。`model_dispatch_used`、`idempotency_conflict` 只查原键。 |
| 429 | `model_quota_exceeded`、`model_dispatch_limited`。 |
| 502 | `model_inference_outcome_unknown` 查原键。`model_connection_failed` 表示平台供应商明确拒绝，原回执为 `released`。 |
| 503 | `platform_model_unavailable` 或 `model_dispatch_storage_unavailable`。 |

单条 Chat 消息最多 24 KiB、总计 60 KiB，最长推理 95 秒。平台预算上限覆盖一次请求，服务端按本轮上下文预留输入余量，并在预算内限制输出 Token。可信实际用量超过预算时保留待核实回执。已确认的请求用旧价结算，账务详情与回滚见[钱包契约](chat-wallet.md#定点账务兼容)。
