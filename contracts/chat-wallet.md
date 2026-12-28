# AetherHub｜通用对话、注册与非现金钱包

## 认证和上线约束

本页文件所有者约束适用于旧认证模式。邮箱会话额外支持由主管理员委派的邮箱管理员，权限及限制见 [2.0 契约](aetherhub-2.0-core.md#本批接口)。旧认证模式不接受此类授权。

生产公网使用同源 HTTPS、短时内存 Bearer 和精确写 Origin。会话属于**账号和租户**，不能由同租户不同账号读取。私有预览的原账号、认证和原工作流保留。新注册只支持公网专用模式，默认关闭；默认不启用任何付费模型或注册，不影响免费功能。

## 通用 AI 对话

本节的平台对话接口用于旧 `cookie` 和 `public-bearer` 环境。2.0 `email-cookie` 的个人模型历史通过[主电脑聊天存储](chat-history-v1.md)使用。会话读写明确指定助手和 `X-Chat-Primary-Device`，写入还需操作 ID。

| 请求 | 行为 |
|---|---|
| `GET /api/chat/capabilities` | `{providers:[{id,available,model?,daily_limit?,used_today?,remaining_today?}],budget_points:8,success_points:7,unit:"points"}`。`used_today` 是 UTC 已派发数；剩余额度扣除待派发预留。模型不可用时无 model 或配额字段。 |
| `GET /api/chat/conversations` | `{items:[{id,title,created_at,updated_at}]}`，只返回当前账号+租户，按更新倒序。 |
| `POST /api/chat/conversations` | `{}` 或 `{title}`（≤80字符），201 返回详情；可带 `Idempotency-Key`，同键同载荷重放 200；最多 40 个会话。 |
| `GET /api/chat/conversations/{id}` | 详情加 `messages`，空为 `[]`。消息 `{id,role,text,created_at,run_id,provider,status?,error?,budget_points?,spent_points?}`；用户项标记任务状态，成功才新增助手项。 |
| `POST /api/chat/conversations/{id}/messages` | `{text,provider:"hopsapi"\|"k1kn"}`，文本非空 ≤4000 UTF‑8 字节，必需 `Idempotency-Key`。201 或同键同消息 200，返回 `{conversation_id,run}`。普通 GET/SSE `/api/runs/{id}` 可观察同账号任务，SSE 是状态快照，非逐 token 流。 |
| `DELETE /api/chat/conversations/{id}` | 204；运行历史和内容立即从 API 移除，删除待派发任务并解冻；已派发依然对账，共用额度和不可变 ledger 不消失。已发往模型的请求不能撤回，不承诺第三方或备份删除。 |

每轮只把同一会话最近最多四对**成功**用户/助手轮和本轮问题发给显式选择的、已配置授权的供应商；最多 9 条和 12000 UTF‑8 字节。用户不能指定系统角色、任意模型、URL、工具或网络；固定系统指令由服务端添加。更换供应商前 UI 必须说明选中新供应商也会接收这段上下文。没有自动备援、重试或虚构回复。上轮 `PENDING/PREPARING/RUNNING/RECONCILING` 时拒绝再发 (`chat_busy`)。供给不可用或所有者闸未开时 503，无任务和扣点；未授权 403，跨账号 404，额度 429，积分不足 409。

和文案共享既有每供应商的 UTC 持久计数、冻结 8 非现金积分、确认成功扣 7、确定未完成退款、含糊凭据保留对账且不再次派发。公网 Hops 仍要求指定 file owner、UTC 闸、隔离两库单所有权、上限 1/day，不因产品增加或删除线程提高；注册账号无供应商、外部付费 GPU 或运营权限。自有设备功能须单独启用并限制在本人节点。旧二进制在加量表结构上可启动；若新聊天已经开过供应商，回退前必须停收并核实两库没有未决任务和额度歧义。无现实付费声称。

## 注册、邀请和钱包

以下旧注册流程适用于 `public-bearer`。2.0 `email-cookie` 只通过邮箱验证核销管理员签发的一次性邀请码，保留钱包签发接口和 24 小时时效。接入示例见 [集成协议](integration.md#20-邮箱会话与任务历史)。

| 请求 | 行为 |
|---|---|
| `GET /api/capabilities` | `registration_available` 表示邀请码注册，`public_registration_available` 表示无邀请码自助注册；两者独立、默认 false。 |
| `POST /api/register` | `{username,password,invite_code?}`，精确 Origin；3–32 个小写 ASCII 用户名字符（字母数字起始，内部可 `_.-`）、12–72 个 UTF-8 字节密码。只有键缺省才是自助模式；提供空/空白、`null`、类型错误、重复、无效或过期邀请码均失败，不降级。201 `{registered:true}`，随后正常登录，不返回会话。保留文件、演示和所有历史用户名（含已撤销），重复/无效统一 400 `registration_unavailable_or_invalid`；可信入口失败 403 `registration_gateway_required`，速率 429 `registration_limited` + `Retry-After`。独立租户、bcrypt 和同事务一次性 +8 非现金积分；邀请也在同事务核销。没有邮箱、手机号或实名校验。 |
| `POST /api/owner/invites` | `{}`，配置的文件所有者且启用注册，201，首次返回 `{code,expires_at}`；只存码的摘要；24h 一次性。 |
| `POST /api/owner/accounts/{username}/revoke` | `{}`，配置的文件所有者只可撤销注册账号，无权覆盖文件账号。204，立即删除该账号会话，重启仍撤销。 |
| `GET /api/wallet` | `{balance_points,available_points,held_points,unit:"points",items,can_issue_codes}`；按 `type=credit\|freeze\|charge\|release` 筛选，`limit` 限量，只有已验证租户账本。 |
| `POST /api/owner/point-codes` | `{points:1..1000}` 整数，配置的文件所有者，201 一次返回 `{code,expires_at}`；24h 一次性。 |
| `POST /api/wallet/redeem` | `{code}` + `Idempotency-Key`。200 返回钱包，消费与入账原子；同账号同键同码可取回结果，不追加；无效或别人已兑的码 400 泛化。 |

`CORE_WALLET_OWNER_USERNAME` 必须是原 file-provisioned 账号；`CORE_INVITE_REGISTRATION=1` 和 `CORE_PUBLIC_REGISTRATION=1` 均需公网 Bearer，默认未设置。自助注册还必须在 Core 配置 `CORE_PUBLIC_REGISTRATION_TRUST_FILE`、在 Next 服务端配置 `AETHER_PUBLIC_REGISTRATION_TRUST_FILE`，使用同一只读随机值文件（64 位小写十六进制，可有一次 LF/CRLF）；不把密钥加载到浏览器或 Caddy。公网只能经 Caddy 访问，Next、Core 不发布宿主端口；Caddy 除去外来 `X-Aether-*`，仅精确注册 POST 按 socket 对端写入 `X-Aether-Client-IP`；Next 只对该路径校验单一地址并以文件值注入 `X-Aether-Registration-Auth`；Core 要求精确单一地址和恒定时间比对匹配的网关凭据，无 `X-Forwarded-For`、直接连接、无证兜底。邀请码注册沿用独立旧限流，不需私有网关头。

自助限流：按 IPv4 地址或 IPv6 /64 每 10 分钟 3 次，全局每 10 分钟 24 次，最多 2 个自助请求同时进入 bcrypt 路径；固定容量内存桶，不持久化地址。数据库按 UTC 日最多新增 48 个自助账号、总共最多 512 个（含已撤销），不挤占邀请专用名额；所有动态账号总计上限 2048（仅处理新建，不删除旧数据）。账户类型标记是旧 JSON 记录的可选字段，无新迁移；关闭注册功能不会令已注册用户无法普通登录。禁止记录/暴露邀请码、口令、网关地址和凭据。非现金积分不可充值、提现、转账、出售或作为价格/供应商发票；原支付能力仍禁用。

## 定点账务兼容

旧 `*_points` 和历史 `*_cents` 字段继续表示整积分。三项免费 CPU 应用新任务始终零预算、零冻结、零扣款。升级前已完成任务及已入账流水按原值读取。升级时尚未完成的三项旧任务继续执行，结算时释放原有未用冻结，保留已入账的消费。

精确金额使用整数 `point_minor`，一整积分等于 100 minor。合并输入、输出 Token 与各自每千 Token 单价的乘积后除以 1000，再向上舍入一次至 1 minor。例 `(2000 × 100 + 1000 × 300) / 1000 = 500` minor，余额 30.00 扣后为 25.00。相同测试单价下，用量 200 输入加 50 输出扣 35 minor，余额 30.00 扣后为 29.65。平台只凭完整有效的供应商用量在授权预留内结算。

钱包和会话均返回 `precision:{"unit":"point_minor","scale":100,"balance_minor":2965,"available_minor":2965,"held_minor":0}`，适用于会话读取、续期和登录响应。钱包的 `items_minor` 按入账先后倒序返回，沿用 `run_id`、`type`、`at`，金额为 `amount_minor`。已入账的模型消费在 `run_id` 中使用独立的 `mb_` 账务标识。钱包的筛选和 `limit` 同样适用于这份精确流水。旧整积分余额和可用余额分别向下取整，旧冻结值为两者之差。旧流水保留能精确表达的整积分条目。`POST /owner/point-codes` 的整积分输入和原有兑换码继续有效。

迁移 `00014_model_billing.sql` 给原流水加可空 `amount_minor`。空值按原金额乘 100 投影，旧序号、金额和时间保留。新增平台价格版本、授权摘要及推理账务字段。冻结、扣款和解冻沿用同一个 PostgreSQL 账本与命名空间锁。Core 保留价格版本和请求回执，超期解冻写入流水并发出脱敏告警。回退先关闭平台受理，持续运行支持本迁移的 Core，确认无未决出站或冻结。写入分数流水后继续使用支持精确账本的二进制。恢复旧快照时须隔离供应商出站，并保留幂等与回执证据。[Core 回退步骤](../services/core/README.md#20-统一模型与平台计费)。
