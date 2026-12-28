# AetherHub｜核心服务

Core 管理应用及内置版本、租户实例、任务、账本和内部运行授权。私有预览中的点数是不可充值、不可提现的非货币记账单位，不是人民币分，也不是正式商业结算。默认没有任何第三方付费调用。

## 启动与配置

| 配置 | 用途 |
|---|---|
| `CORE_MODE` | `demo`（默认，本地固定演示身份）；`private`（明确配置的预览，仅受控入口） |
| `CORE_AUTH_MODE` | `cookie`（默认，SSH 环回）；另可选 `public-bearer`，仅 `private` 与严格 HTTPS 来源，必须另行通过发布审核；不用 Cookie，真实媒体禁用 |
| `CORE_ACCOUNTS_FILE` | 私有 API 需要的只读 JSON 数组，每项包含 `username`、`tenant_id`、`display_name`、bcrypt `password_hash`，可选 `initial_points`；禁止使用内置演示身份 |
| `DATABASE_URL` | 私有模式必填，API、Gateway、Worker 共用；Goose 迁移与 pgx 事务；演示与私有状态隔离 |
| `STATE_PATH` | 仅本地演示备用，默认 `./data/core.json`；多进程用同一私有路径 |
| `CORE_ADDR` / `GATEWAY_ADDR` | 默认 `127.0.0.1:8080` / `127.0.0.1:8081`；不直接向公网发布 |
| `CORE_INLINE_WORKER` | 本地默认开启；分离部署设为 `false`，分别运行 `go run ./cmd/api`、`go run ./cmd/worker`、`go run ./cmd/gateway` |
| `PLATFORM_ORIGIN` | 校验浏览器写请求来源；私有使用 HTTPS 或 SSH 转发后的 HTTP 环回来源 |
| `ASSIST_URL` / `STUDIO_URL` / `RUNTIME_SECRET` | 固定内部服务地址及共享认证；助手必须可用才能生成实际离线结果；媒体运行时未配置则拒绝 |
| `HOPSAPI_API_KEY_FILE` / `HOPSAPI_MODEL` | 只在私有 API/Worker 可选启用；凭据来自受保护绝对路径，模型为操作者所选；不得把密钥写进仓库或环境值 |
| `K1KN_API_KEY_FILE` / `K1KN_MODEL` | 可选 OpenAI 兼容 K1KN；与 HopsAPI 固定地址、文件、模型和配置完全独立，默认关闭 |
| `HOPSAPI_DAILY_MAX_REQUESTS` / `K1KN_DAILY_MAX_REQUESTS` | 数据库中分别限制每 UTC 日最多派发数（分别默认 10 和 1，范围 1–50；公网 Hops 必须为 1）；不是外部供应商费用上限 |
| `HOPSAPI_OPERATOR_USERNAME` / `HOPSAPI_NOT_BEFORE_UTC` | 仅公网启用 Hops 时必需，API 与 Worker 共用；已核验账户、标准 `YYYY-MM-DDT00:00:00Z`。过早启动的进程不会自动跨日开放，运维还须执行单所有权和两库审批围栏；K1KN 可启用时有对应 `K1KN_` 配置 |
| `CORE_GPU_OPERATOR_USERNAME` / `CORE_GPU_WORKER_TOKEN_FILE` | 可选只开操作员的无费用固定样例预约，默认关闭；Worker 使用独立受保护凭据，不与浏览器会话共用。`CORE_GPU_DISPATCH_APPROVED=1` 在无独立供应商验真适配器时拒绝启动，不是绕过开关 |

私有账户在启动时仅补发一次配置的非货币赠送点数。默认会话 Cookie 为 HttpOnly、24 小时到期；公开专用 Bearer 模式只在登录响应返回 15 分钟绝对有效、可撤销的令牌，不读取或设置 Cookie，写操作必须提供唯一精确的 HTTPS Origin。浏览器端只在内存保存令牌。服务器仅存会话摘要，绑定账号、租户、凭据版本与会话传递方式，撤销账号或轮换密码后旧会话失效（升级前创建的私有会话也需重新登录）。写操作检查来源并从有效会话派生租户。私有 Core 对登录设置有界账号桶和进程级速率/并发上限，不信任转发头；身份确认结果写脱敏日志，限流日志抽样。公开入口还须经过独立审批、TLS、鉴权与入口限流验证。更换存储前先备份并停止旧二进制的所有写入进程，旧单文档状态只在 `demo` 空数据空间迁移一次，`private` 不读取该文档。切换后不要将仅识别旧表的进程接到新状态上进行回滚。

### 2.0 邮箱认证

`CORE_AUTH_MODE=email-cookie` 要求 `CORE_MODE=private`、独立 PostgreSQL 数据库 `aetherhub_v2` 和精确的 HTTPS `PLATFORM_ORIGIN`。本地入口为 `https://127.0.0.2:56443`。选择 `CORE_EMAIL_DELIVERY=local-smtp` 时，`CORE_EMAIL_LOCAL_SMTP` 必须是字面的环回 IP 与端口。发信网关与 Core 共用 `CORE_EMAIL_GATEWAY_TRUST_FILE` 中的密钥，Core 使用另一份 `CORE_EMAIL_CODE_KEY_FILE` 校验验证码。两个变量均指向受保护密钥文件的绝对路径。

`CORE_PUBLIC_REGISTRATION` 默认关闭。设为 `1` 后，首次注册必须在验证邮箱时核销一次性邀请码并领取 30 点。已绑定身份可免邀登录。只有配置为 `CORE_WALLET_OWNER_USERNAME` 且已完成邮箱绑定的管理员可以从原钱包接口签发 24 小时邀请码。关闭注册时仅向已绑定邮箱投递，两种邮箱均返回相同的 202 和冷却时间。`CORE_EMAIL_HOURLY_LIMIT` 默认为单邮箱每小时五次。Cookie 会话滑动有效期为七天，最晚在首次登录后 30 天过期。旧密码登录、独立注册和平台聊天写入在此模式关闭。错误码和响应示例见 [集成契约](../../contracts/integration.md)。

| 邮件配置 | 部署条件 |
| --- | --- |
| 离线 `CORE_EMAIL_DELIVERY=local-smtp` | 回环 HTTPS 入口与字面回环 SMTP 地址。Core 只接受 `@example.test`，包括测试管理员。Mailpit 同时限制收件域及绑定回环，关闭转发与版本联网检查。此模式仅读网关和验码配置，SES 凭据不参与。 |
| 隔离真实联调 `CORE_EMAIL_DELIVERY=tencent-ses-integration` | 字面回环 HTTPS 入口、独立数据库和网关、显式配置唯一 `CORE_EMAIL_SES_INTEGRATION_RECIPIENT`。Core 在验证码入口及 SES 请求前核对收件人，邮箱不在名单时返回 400 `invalid_email`。配置管理员地址时须等于该地址。使用独立受限的 SES 凭据与获准测试模板，只允许 SES 固定 HTTPS 出站。首次注册联调依赖隔离环境中的一次性邀请码和开放邀请注册。 |
| 正式 `CORE_EMAIL_DELIVERY=tencent-ses` | 精确 `https://deepaichain.net`，使用已验证的 `notify.deepaichain.net` 和发件地址 `login@notify.deepaichain.net`。 |
| IP 邀请内测 `CORE_EMAIL_DELIVERY=tencent-ses-ip-invite` | 仅限固定 HTTPS IP 入口及已配置的管理员。受邀邮箱须在发码时提供有效邀请，核销与首次注册在同一事务中完成。未提供邀请时只向已绑定邮箱发送。详情见 [IP 内测部署](../../deploy/v2/README.md#公网-ip-内测)。 |
| 双邮箱验收 `CORE_EMAIL_DELIVERY=tencent-ses-ip-test` | 固定 HTTPS IP 入口。只允许管理员和一个不同的 `CORE_EMAIL_IP_TEST_MEMBER` 收码，注册仍需邀请。 |

SES 模式均要求设置 `CORE_EMAIL_SES_REGION`、`CORE_EMAIL_SES_TEMPLATE_ID` 和两个独立的 `CORE_EMAIL_SES_SECRET_ID_FILE`、`CORE_EMAIL_SES_SECRET_KEY_FILE` 绝对路径。模板变量名为 `code`。Core 调用固定 `SendEmail` 触发邮件接口，不跟随重定向。响应获接受只说明 SES 接收发送请求，邮箱收码是独立的联调验收项。[腾讯云 SendEmail 接口](https://cloud.tencent.com/document/api/1288/51034)

邮箱身份和挑战使用已有加量迁移 `00011_email_auth.sql`。切换前在独立库验证迁移和入口，将旧密码模式账号与既有邮箱身份分开处理。回退时停邮箱写入口并切回兼容的 Core 与入口配置，保留邮箱身份、挑战、已核销邀请码和账本。已签发邮箱 Cookie 只能在支持该会话的版本续期。

2.0 Windows 下载仅供内测。已通过邀请注册且有效的账号、保留资格的既有 2.0 注册账号和已获准的节点操作员可以查看获批包、同意条款和取包。匿名目录只提供内测状态。基础版和签名 CUDA 版仍需独立批准及预先验证 Authenticode，Core 同时检查嵌入证书表。专用未签名测试渠道仅适用于 CUDA，并要求用户单独同意未签名风险。

### 2.0 主电脑聊天存储

单 Core 进程在内存中转发六种会话操作，迁移 `00012_chat_primary_device.sql` 只增加账号与主电脑的绑定元数据。节点在 Windows amd64 上明确启用并通过心跳声明 `chat-history-v1`，浏览器随后指定当前在线主电脑。一次设备轮询最多 15 秒，一次浏览器操作最多 20 秒。每台设备最多一个已领取请求、四个待处理请求（包含已领取），全局最多 32 个浏览器操作、64 个等待中的设备轮询。详情的请求响应、错误与重试约定见[主电脑聊天存储契约](../../contracts/chat-history-v1.md)。

路径 B 的个人及平台模型联测使用[本机模型模拟入口](LOCAL_MODEL_FIXTURE.md)。该入口有独立构建标签、PostgreSQL 实例、Mailpit 和回环端口。

### 2.0 统一模型与平台计费

统一推理覆盖 GPT 原生 Chat Completions、Gemini 原生 `generateContent`、HopsAPI 的 Chat Completions 模型以及 `chat`、`copy`、`livetalking_text` 三个用途。个人使用加密登记的 Key，推理不读写钱包。平台 Key 仅由服务端在获准出站时解密。注册账号的消费权通过目录、每次明确选型及会话授权控制。管理员独占模型配置和不可变的价格版本。个人平台回执都依当前账号和租户读取。

| 配置 | 部署要求 |
| --- | --- |
| PostgreSQL、认证及入口 | 使用独立 `aetherhub_v2` 或既有获准的 PostgreSQL 账号模式，挂载服务端加密主密钥并保护备份。代理须允许推理 JSON 至 384 KiB，并为整个请求留足约 105 秒。 |
| `CORE_MODEL_SERVICES_ENABLED=1` | 启用登记。设置 `CORE_MODEL_SERVICE_MASTER_KEY_FILE` 为受保护的独立 64 位小写十六进制主密钥文件的绝对路径。 |
| `CORE_MODEL_SERVICES_TRANSPORT_ENABLED=1` | 开启元数据检查。它与文字推理开关独立。 |
| `CORE_MODEL_SERVICES_INFERENCE_ENABLED=1` | 显式允许个人推理。登记和推理默认关闭。 |
| `CORE_MODEL_SERVICES_PLATFORM_OWNER_USERNAME` | 使用指定文件账号管理平台服务及价格。邮箱模式用已绑定同一文件账号的管理员会话。 |
| `CORE_PLATFORM_MODEL_BILLING_ENABLED=1` | 默认 0。依赖前述登记、推理、管理员、批准的中继及显式核实期。平台服务、模型、Key、价格和 UTC 日请求及预算上限均需逐项配置。Core 没有生产默认费率。 |
| `CORE_PLATFORM_MODEL_REVIEW_TTL` | 超出 105 秒接收期后继续冻结的核实时长，允许 `1m` 到 `168h`。配置只影响新受理记录，已有请求保存绝对到期时间。 |
| 固定出口 | Core 和 relay 各设置 `EGRESS_POLICY=approved-presets-v1`、批准预设和完整禁止 CIDR，分别使用 `CORE_MODEL_SERVICES_*` 和 `RELAY_*` 的对应变量。原生 OpenAI 或 Gemini 通过中继时，两端显式启用 `official-text-v1` profile。另配置原有 mTLS 证书与叶指纹、独立受信 DoT 及固定中继地址。见[模型出站契约](../../contracts/model-provider-egress.md)。 |

每次平台受理在同一事务中写入请求摘要、不可变价格版本和冻结，预算检查与原钱包写入共用 namespace 锁。平台 Gemini 目录仅提供符合[输出预算限制](../../contracts/model-inference.md)的稳定 `gemini-2.5-flash-lite`。供应商明确拒绝立即解冻。Core 已取得完整、有效且在冻结范围内的用量时，原连接取消后仍按受理快照结算一次，正文随断线丢弃。矛盾、越界或无法确认的用量进入 `pending_review`，无自动重发。普通 Core API 在公开账号模式中启动即扫描逾期记录，之后每 30 秒扫描，平台新受理关闭时仍执行。解冻与写回执在同一事务内。关注日志 `expired platform model reservations released without settlement` 与 `platform model billing expiry sweep failed`，按主体回执和钱包流水核对。当前无可验证的供应商异步补账接口。

**迁移与回退**

1. 暂停新受理，备份数据库与独立的模型主密钥。用数据库副本核对 [00014 迁移](internal/core/migrations/00014_model_billing.sql) 前后的旧账本序号、金额、余额、冻结和在途任务。旧账本无需回填或重写。先以平台计费关闭启动新 Core。
2. 回退时关闭平台计费及相关出站入口，用支持 00014 的版本继续提供钱包、回执和逾期解冻。核对无未完成冻结后，再按兼容版本做二进制回退。已经产生分数流水时，兼容版本必须支持 `amount_minor`，否则使用关开关的新版。保留 00014 结构及全部账务数据。
3. 灾难恢复旧时间点前，隔离供应商出站，保留已受理键与回执证据。对账并等原可能受理键越过有效窗口后再恢复；不自动补发旧请求。

本批 Gemini 和断线修复无额外数据库迁移。回退到未修复版本期间保持平台收费关闭并继续处理旧冻结。`chat-history-v1` 单条上限调整为 24 KiB，数据库与本机存档版本沿用。启用长消息前同时核对 Core 与 Windows Node 均支持 24576 字节。恢复到旧客户端前先暂停聊天存储，保留绑定及原机归档，见[存档兼容](../../contracts/chat-history-v1.md)。

接口样例、计费状态和错误码见 [2.0 契约](../../contracts/aetherhub-2.0-core.md)、[推理契约](../../contracts/model-inference.md)和[钱包契约](../../contracts/chat-wallet.md)。

## 任务、付款与对账

- 同一租户同一 `Idempotency-Key` 加相同请求返回原任务；请求不同返回冲突。创建任务、冻结预算、写调度记录在同一事务。任务记录固定版本、权限、实例配置快照和费率；停止不删除实例。
- `copywriter` 本地模板、`csv-insights` 和 `knowledge-digest` 的 `copy` 任务由 Worker 调用 CPU 工作流服务执行。零积分用户可提交，旧客户端合法正预算按零预算受理，新任务不写冻结、消费或释放流水。升级前已结算任务保持原账，未结算旧任务继续执行，释放未用冻结。本批免费规则不新增迁移。API 与 Worker 应使用同一版本，部署或回退时先暂停受理并排空这三类在途任务，避免旧 Worker 以收费规则接手零预算任务。浏览器对接见 [2.0 契约](../../contracts/aetherhub-2.0-core.md)。
- 旧账号模式保留历史 `hopsapi`、`k1kn` 任务及其账务语义。2.0 邮箱模式的新应用模型请求走统一推理。免费 `copy` 工作流、历史任务状态及历史账本独立读取。
- 实时媒体任务在首次成功信令后开始计时，预算预留 30 秒回收额，在软上限立即撤权。首次停止时间固定；仅可从实际带时间的释放回执核算正常回收费用，最多计 30 秒。不确认时保留冻结并进入对账、继续检查，超时时写入任务审计事件；仅有成功布尔值的回执不记未经证明的回收费用。WebRTC 信令成功并不证明音视频播放或 GPU 回收；默认私有部署不启用实时 GPU。
- 单次真实 GPU 验收预约与分配分离，不扣预览点，也不会自动租用。唯一占位写入 PostgreSQL、停机或过期不会重置。代码 ≤30 秒，启动/释放独立，最坏总价 ≤¥20。无独立供应商核验时，Worker 报告只保留待对账，不标记成功。见 [GPU 验收契约](../../contracts/gpu-lifecycle.md)。
- 微信支付、支付宝、USDC、实名手机号 GPU 试用及 K1KN 商业账单对账仍不可用；无未核验入账接口。允许未来接入的前提是准备好独立的验签/回执、合规和运营配置。不可把本地固定演示身份或私有预览当正式账号系统。

## 验证

2.0 认证和运行历史集成测试使用 `CORE_EMAIL_TEST_DATABASE_URL`，指向本轮专用实例中名为 `aetherhub_v2` 的空测试库。测试连接需要 `CREATE SCHEMA` 权限，用例各自在临时 schema 中使用合成数据。设置变量后，在本目录执行 `go test -count=1 ./internal/core -run '^TestPostgresEmail'`。

在本目录运行 `go test ./...`。另用拥有 `CREATE SCHEMA` 权限的一次性测试数据库运行 `CORE_TEST_DATABASE_URL=… go test ./internal/core -run '^TestPostgres' -count=1`（在 PowerShell 中用 `$env:CORE_TEST_DATABASE_URL` 设置）。数据库测试不应连接生产或私有预览实库。浏览器接口见[集成协议](../../contracts/integration.md)。
