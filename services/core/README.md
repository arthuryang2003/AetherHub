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

## 任务、付款与对账

- 同一租户同一 `Idempotency-Key` 加相同请求返回原任务；请求不同返回冲突。创建任务、冻结预算、写调度记录在同一事务。任务记录固定版本、权限、实例配置快照和费率；停止不删除实例。
- `copywriter` 本地模板、`csv-insights` 和 `knowledge-digest` 由 Worker 执行，不调用付费服务。私有预览成功时扣 3 个赠送点用于验算账本，输入错误或执行失败不扣点。无任务的浏览器预览完全免费。
- `hopsapi`、`k1kn` 只适用于显式授权 `model` 的 `copywriter`，最低预算 8 点；确认完整回执后在已预占内扣 7 个赠送点。每任务只向显式选择的固定端点派发一次，限制输入、输出、超时和每日请求数。独立记录所选模型、供应商请求号和 token 用量，不将这些当采购账单。连接结果未知、响应未确认或恢复时发现已派发标记时，进入 `RECONCILING` 留存预占，绝不自动重试或切换到另一提供方、模板。当前无权威的异步供应商查证入口，不能自动清除这种预占。
- 实时媒体任务在首次成功信令后开始计时，预算预留 30 秒回收额，在软上限立即撤权。首次停止时间固定；仅可从实际带时间的释放回执核算正常回收费用，最多计 30 秒。不确认时保留冻结并进入对账、继续检查，超时时写入任务审计事件；仅有成功布尔值的回执不记未经证明的回收费用。WebRTC 信令成功并不证明音视频播放或 GPU 回收；默认私有部署不启用实时 GPU。
- 单次真实 GPU 验收预约与分配分离，不扣预览点，也不会自动租用。唯一占位写入 PostgreSQL、停机或过期不会重置。代码 ≤30 秒，启动/释放独立，最坏总价 ≤¥20。无独立供应商核验时，Worker 报告只保留待对账，不标记成功。见 [GPU 验收契约](../../contracts/gpu-lifecycle.md)。
- 微信支付、支付宝、USDC、实名手机号 GPU 试用及 K1KN 商业账单对账仍不可用；无未核验入账接口。允许未来接入的前提是准备好独立的验签/回执、合规和运营配置。不可把本地固定演示身份或私有预览当正式账号系统。

## 验证

在本目录运行 `go test ./...`。另用拥有 `CREATE SCHEMA` 权限的一次性测试数据库运行 `CORE_TEST_DATABASE_URL=… go test ./internal/core -run '^TestPostgres' -count=1`（在 PowerShell 中用 `$env:CORE_TEST_DATABASE_URL` 设置）。数据库测试不应连接生产或私有预览实库。浏览器接口见[集成协议](../../contracts/integration.md)。
