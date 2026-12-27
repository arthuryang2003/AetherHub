# AetherHub｜个人及平台模型服务登记

模型配置、连通性、推理与平台计费分别受控。上游传输、个人推理和平台计费均默认关闭。用户明确选择并授权后，Core 才向对应供应商发送本轮文本。

## 账号及安全

- 已验证的 2.0 邮箱会话及旧公网 Bearer 会话可使用个人登记。个人数据及默认选择归当前**账号及租户**。平台管理为 `/api/platform/model-services` 的独立命名空间，只对指定的现有文件账号开放。
- API key 只写，8–1024 个非空白可打印 ASCII 字符；不出现在响应、日志、数据库明文、查询参数或客户端长期存储。服务端常驻专用 AES-256-GCM 文件密钥，只存随机 nonce 的加密信封；关联数据绑定账号、租户、服务、密钥修订、服务类型与规范地址。不复用/导入旧供应商配置密钥。目的地改变必须明确输入新 API key；只改名称时省略即可保留。
- `CORE_MODEL_SERVICES_ENABLED=1` 需要 `CORE_MODEL_SERVICE_MASTER_KEY_FILE` 绝对路径、只读普通文件（64 小写十六进制随机字符，可带单个 LF 或 CRLF）；文件与数据库备份分开保护，必须能取回原钥匙，不会重建或自动轮换。启用登记时启动核验现有信封；缺失/错误密钥且已有记录时拒绝启动候选，不能接手原账号流量。`CORE_MODEL_SERVICES_PLATFORM_OWNER_USERNAME` 可选，须指向文件账号。真实 PG 使用加量迁移 00008，回退只更换旧二进制、保留表与数据；不执行降迁移。
- `CORE_MODEL_SERVICES_TRANSPORT_ENABLED=1` 开启元数据探测。`CORE_MODEL_SERVICES_INFERENCE_ENABLED=1` 开启个人文字推理，须使用 PostgreSQL 的 `email-cookie` 或旧 `public-bearer`。两者均依赖登记。平台计费另需独立开关、指定文件管理员、明确核实期及批准的出站中继。关闭计费时管理员可先登记和定价。[Core 部署配置](../services/core/README.md#20-统一模型与平台计费)。
- 批准出站使用固定 HTTPS/443 预设，核对每个 DNS 结果，拨号固定公网 IP 并验证 TLS 主机名。运行时禁止代理、重定向和自动重试。自定义 HTTPS 地址可登记，出站仍由固定预设名单决定。[模型出站规则](model-provider-egress.md)。

## 浏览器接口

个人前缀 `/api/model-services`，平台管理员前缀 `/api/platform/model-services`。路径 `:id` 是 `ms_` 加 48 位小写十六进制，模型 `:model_id` 是 `mm_` 加同样后缀。2.0 `email-cookie` 使用同源会话 Cookie，旧 `public-bearer` 使用 Bearer。写请求需同源 Origin，禁止 Node-Lease 和查询参数。登记和元数据 JSON 正文上限 8 KiB，推理 384 KiB，另有解码后的字节限制。错误 `{error:{code,message}}`。跨范围 404、缺少登录 401、版本不一致 409 `model_revision_conflict`。

| 路径 | 契约 |
|---|---|
| `GET /` | `{available,transport_available,inference_available,platform_manage_available,items,default?}`，未设置省略 `default`。平台管理空间用 `transport_available` 显示探测能力，普通用户用平台目录判断推理是否可选。 |
| `POST /` | `{name,provider_kind,base_url?,api_key,enabled?}` → 201；`enabled` 默认真，`models:[]`。同一范围最多 12 项，全库 1024 项。 |
| `GET /:id` | 200 安全服务 DTO。 |
| `PATCH /:id` | `{revision,name?,provider_kind?,base_url?,api_key?,enabled?}` → 200。至少更新一项；不允许通过空值清除 key，应停用/删除。 |
| `DELETE /:id` | `If-Match: "<revision>"` → 204，删除服务及其默认引用。 |
| `POST /:id/models` | `{revision,model,name,enabled?}` → 201 更新后的服务 DTO；每服务最多 32 个模型。 |
| `PATCH /:id/models/:model_id` | `{revision,model?,name?,enabled?}` → 200 更新后的服务 DTO；替换上游模型 ID、停用模型/服务或变更端点会清除原默认。 |
| `DELETE /:id/models/:model_id` | `If-Match: "<revision>"` → 204，清除该模型的默认引用。 |
| `PUT /default` | `{service_id,model_id}` → 200 同形对象；只接受同范围已启用服务/模型。配置默认不会自动发送文本。 |
| `DELETE /default` | 204。 |
| `POST /:id/connection`、`POST /:id/models/refresh` | `{revision,consent:true}` 触发一次元数据检查。平台探测另依赖平台开关。关闭时 503 `model_transport_unavailable`。返回 `{status:"reachable",latency_ms,models:[上游 ID...]}`。账号或配置变更则不展示迟到结果。 |
| `POST /:id/test` | 个人 `{model_id,revision,consent:true,idempotency_key,text}`，`text` 不超过 4000 UTF-8 字节；用途固定 `inference_test`，与元数据检查不同，独立推理开关控制。 |
| `GET /:id/usage` | `{items:[...]}`，个人最近 30 天最多 50 条带真实供应商自报用量的已确认记录，无记录 `[]`；平台仍 `[]`。条目只有 `model_id,purpose,reported_at,input_tokens,output_tokens,total_tokens,source:"provider_reported",wallet_points_charged:0`。 |
| `PUT /api/platform/model-services/:id/models/:model_id/pricing` | 管理员提交当前修订及两项每千 Token 价格和两个 UTC 日限额。200 返回新 `revision`、`pricing`、`quota`。GET 平台登记列表和详情也给出各模型的当前 `pricing`、`quota`。 |
| `GET /api/platform/model-catalog` | 普通账号可读取 `{available,items}`。目录包含启用、密钥已配置、固定出口获准且已定价的可收费模型。平台 Gemini 还须符合[输出预算限制](model-inference.md)。目录不投影凭据配置。平台消费回执在 `GET /api/model-inference/{key}`，钱包流水在 `GET /api/wallet`。 |

服务 DTO `{id,name,provider_kind,base_url,scope,credential_configured,enabled,revision,models:[{id,model,name,enabled}]}`。服务修订在服务、模型或定价修改时递增。固定预设 `openai`、`gemini`、`deepseek`、`hops`、`k1kn` 省略 `base_url`。`openai-compatible` 接受严格 HTTPS DNS 名称与固定 API 前缀。Gemini 固定使用 `https://generativelanguage.googleapis.com/v1beta`，OpenAI 固定使用 `https://api.openai.com/v1`，HopsAPI 固定使用 `https://hopsapi.com/v1` 的 Chat Completions。配置保存只处理本地数据。

请求样例、授权与错误码见 [2.0 对接契约](aetherhub-2.0-core.md)。
