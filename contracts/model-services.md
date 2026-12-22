# AetherHub｜模型服务登记与个人 BYOK

模型登记保留旧账号、注册、聊天历史、钱包和免费预览。保存设置不表示已连通、已推理或已计费。已冻结的 `a1d` 登记候选关闭上游传输和推理；本文的下一阶段个人 BYOK 也默认关闭，不能据此宣告上线。不存在默认外发、自动重试、供应商回退、积分冻结/收费或储值。不开放平台付费、节点 Ollama 或远程节点遥测/控制。

## 账号及安全

- 仅在公网已验证 Bearer 会话下；个人数据归当前**账号及租户**，包括其默认选择。同租户的另一个账号同样不能读写。平台管理为 `/api/platform/model-services` 的独立命名空间，只对指定的现有文件账号开；不会继承个人内容或向其他账号开放平台额度。
- API key 只写，8–1024 个非空白可打印 ASCII 字符；不出现在响应、日志、数据库明文、查询参数或客户端长期存储。服务端常驻专用 AES-256-GCM 文件密钥，只存随机 nonce 的加密信封；关联数据绑定账号、租户、服务、密钥修订、服务类型与规范地址。不复用/导入旧供应商配置密钥。目的地改变必须明确输入新 API key；只改名称时省略即可保留。
- `CORE_MODEL_SERVICES_ENABLED=1` 需要 `CORE_MODEL_SERVICE_MASTER_KEY_FILE` 绝对路径、只读普通文件（64 小写十六进制随机字符，可带单个 LF 或 CRLF）；文件与数据库备份分开保护，必须能取回原钥匙，不会重建或自动轮换。启用登记时启动核验现有信封；缺失/错误密钥且已有记录时拒绝启动候选，不能接手原账号流量。`CORE_MODEL_SERVICES_PLATFORM_OWNER_USERNAME` 可选，须指向文件账号。真实 PG 使用加量迁移 00008，回退只更换旧二进制、保留表与数据；不执行降迁移。
- `CORE_MODEL_SERVICES_TRANSPORT_ENABLED=1` 只开个人元数据探测；`CORE_MODEL_SERVICES_INFERENCE_ENABLED=1` 独立开个人文本推理，仅接受私有 PostgreSQL 的公网 Bearer 模式。均默认 `0`，且启用各自仍依赖登记。上线前必须独立验证部署网络拒绝内部与自有公网、拒绝直连绕行；Core 只用 HTTPS/443，核对每个 DNS 结果、拨号固定公网 IP 并正常验证 TLS 主机名，不使用代理/重定向/重试。实际测试仅使用隔离 PG、mock 和 TLS 测试设施，不接触实际供应商。生产预设白名单、运维 CIDR 和部署分层约束见 [model-provider-egress.md](./model-provider-egress.md)；自定义地址只可登记，不可在此模式出站。

## 浏览器接口

个人前缀 `/api/model-services`，平台管理员前缀 `/api/platform/model-services`。路径 `:id` 是 `ms_` 加 48 位小写十六进制，模型 `:model_id` 是 `mm_` 加同样后缀。写请求需同源 Origin；不接受 Cookie、Node-Lease 或查询参数。JSON 拒绝重复/未知键、所需字段中的 `null` 和超限正文（登记/元数据 8 KiB，推理 80 KiB，另有解码后的字节限制）。错误 `{error:{code,message}}`；跨范围 404、缺少登录 401、版本不一致 409 `model_revision_conflict`，客户端不要自动重试。

| 路径 | 契约 |
|---|---|
| `GET /` | `{available,transport_available,inference_available,platform_manage_available,items,default?}`，未设置省略 `default`。`transport_available` 与 `inference_available` 独立，平台空间两个值均为 false。 |
| `POST /` | `{name,provider_kind,base_url?,api_key,enabled?}` → 201；`enabled` 默认真，`models:[]`。同一范围最多 12 项，全库 1024 项。 |
| `GET /:id` | 200 安全服务 DTO。 |
| `PATCH /:id` | `{revision,name?,provider_kind?,base_url?,api_key?,enabled?}` → 200。至少更新一项；不允许通过空值清除 key，应停用/删除。 |
| `DELETE /:id` | `If-Match: "<revision>"` → 204，删除服务及其默认引用。 |
| `POST /:id/models` | `{revision,model,name,enabled?}` → 201 更新后的服务 DTO；每服务最多 32 个模型。 |
| `PATCH /:id/models/:model_id` | `{revision,model?,name?,enabled?}` → 200 更新后的服务 DTO；替换上游模型 ID、停用模型/服务或变更端点会清除原默认。 |
| `DELETE /:id/models/:model_id` | `If-Match: "<revision>"` → 204，清除该模型的默认引用。 |
| `PUT /default` | `{service_id,model_id}` → 200 同形对象；只接受同范围已启用服务/模型。配置默认不会自动发送文本。 |
| `DELETE /default` | 204。 |
| `POST /:id/connection`、`POST /:id/models/refresh` | 个人 `{revision,consent:true}`，一次固定 `GET /models`；关闭时 503 `model_transport_unavailable`。返回 `{status:"reachable",latency_ms,models:[上游 ID...]}`，不自动存模型，不代表推理或计费。接纳后使用原修订快照；账号或配置变更则不展示迟到结果。 |
| `POST /:id/test` | 个人 `{model_id,revision,consent:true,idempotency_key,text}`，`text` 不超过 4000 UTF-8 字节；用途固定 `inference_test`，与元数据检查不同，独立推理开关控制。 |
| `GET /:id/usage` | `{items:[...]}`，个人最近 30 天最多 50 条带真实供应商自报用量的已确认记录，无记录 `[]`；平台仍 `[]`。条目只有 `model_id,purpose,reported_at,input_tokens,output_tokens,total_tokens,source:"provider_reported",wallet_points_charged:0`。 |

服务 DTO `{id,name,provider_kind,base_url,scope,credential_configured,enabled,revision,models:[{id,model,name,enabled}]}`。服务修订在服务/模型修改时递增；持久化完全不同的密钥修订防止串用。固定服务 `openai`、`deepseek`、`hops`、`k1kn` 的地址不能提交覆盖；`openai-compatible` 接受严格 HTTPS DNS 名称与固定 API 前缀。禁止包含用户凭证、查询、片段、任意路径或本机/内部地址。配置写入不会触发 DNS 或上游验证。
