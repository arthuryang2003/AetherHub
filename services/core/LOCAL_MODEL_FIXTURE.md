# 路径 B 本机模型联测

`cmd/local-model-fixture` 是独立测试入口。进程内适配器覆盖个人和平台的 OpenAI、Gemini 与 HopsAPI，校验固定预设、规范地址和合成 Key。模型适配器没有 DNS、套接字或 HTTP 客户端。邮箱、邀请、Cookie、加密配置、推理受理、回执和计费走 Core 与隔离 PostgreSQL。回复与实例带本地模拟标识。

## Windows 离线构建和启动

在 `services/core` 执行。示例使用工作区已有的原生可执行文件和 Go 缓存，运行状态和输出均在本模块的 `.aether/local-model-fixture`。

```powershell
$fixtureOutput = "$PWD/.aether/local-model-fixture"
New-Item -ItemType Directory -Path $fixtureOutput,"$PWD/.aether/tmp" -Force | Out-Null
$fixtureGo = "$PWD/.aether/toolchain/golang.org/toolchain@v0.0.1-go1.24.11.windows-amd64/bin/go.exe"
$env:GOTOOLCHAIN = 'local'
$env:GOENV = 'off'
$env:GOWORK = 'off'
$env:GOTELEMETRY = 'off'
$env:GOTELEMETRYDIR = "$fixtureOutput/telemetry"
$env:GOPROXY = 'off'
$env:GOSUMDB = 'off'
$env:CGO_ENABLED = '0'
$env:GOPATH = "$PWD/.aether/gopath"
$env:GOMODCACHE = "$PWD/.aether/mod"
$env:GOCACHE = "$PWD/.aether/cache"
$env:GOTMPDIR = "$PWD/.aether/tmp"
$env:TEMP = $env:GOTMPDIR
$env:TMP = $env:GOTMPDIR

& $fixtureGo build -mod=readonly -trimpath -buildvcs=false -tags=aetherhub_local_model_fixture -o "$fixtureOutput/local-model-fixture.exe" ./cmd/local-model-fixture
& $fixtureGo build -mod=readonly -trimpath -buildvcs=false -o "$fixtureOutput/core-ordinary.exe" ./cmd/api
& $fixtureGo build -mod=readonly -trimpath -buildvcs=false -o "$fixtureOutput/account-hash.exe" ../../deploy/aetherhash.go

py -3.10 -B -u test/local_model_fixture.py --pg-bin ../../deploy/.aether/postgres/bin --mailpit ../../deploy/.aether/mailpit/mailpit.exe --go $fixtureGo
```

最后一条命令使用新的运行目录，执行真实 HTTP、邮箱验证码和 PG 回归，结束后关闭自己启动的进程。PostgreSQL 工具和运行目录需要可用的 ASCII 短路径。将 `--go $fixtureGo` 换为 `--serve` 可持续运行隔离 Core、PostgreSQL 和 Mailpit。每次调用都会新建运行目录和数据，按 Ctrl+C 关闭本次进程。端口已占用时退出，运维工具路径仅用于读取，不复用任何 deploy 实例或运行状态。

## Deploy 与 QA 接线

| 用途 | 固定位置 |
| --- | --- |
| 浏览器和 Windows 节点的 HTTPS Origin | `https://127.0.0.3:57643` |
| Core HTTP，网关上游 | `127.0.0.1:57680` |
| PostgreSQL，SCRAM 认证 | `127.0.0.1:57632/aetherhub_v2` |
| Mailpit SMTP / Web | `127.0.0.1:57625` / `http://127.0.0.1:57685` |

- 启动脚本中的 `config` 是完整 Core 配置。单独接线时使用该配置以及本次合成账号文件、邮箱网关密钥、验证码密钥、模型加密主密钥文件。三个密钥文件各用独立的 64 位小写十六进制随机值。密码使用本次专用 PG 的合成密码。禁止复用 QA、发布或现网目录及文件。
- Core 仅接受指定的回环监听和 HTTPS Origin、`private`、`email-cookie`、`local-smtp`、邀请注册、合成文件操作员和 `@example.test`。GPU、历史平台供应商、助手和 Studio 上游关闭。真实 `CORE_MODEL_SERVICES_TRANSPORT_ENABLED`、`CORE_MODEL_SERVICES_INFERENCE_ENABLED` 开关均为 `0`，环境拒绝透传付费开关或真实中继配置。带标签入口验证完隔离环境后，才装入内存模型以及核实期为 1 分钟的隔离平台计费。
- PostgreSQL 仅监听字面环回地址，使用角色 `aether_model_fixture`、名称 `aetherhub_v2`、`sslmode=disable` 和 `fixture_` 加 32 位随机小写十六进制密码。PG 启动参数 `-c aetherhub.local_model_fixture=<本次实例 ID>` 必须与 `AETHER_LOCAL_MODEL_FIXTURE_INSTANCE` 一致。Core 在迁移前核对该标识、数据库名与角色。Mailpit 限制收件域 `@example.test`，关闭反向 DNS 和版本检查。
- 网关使用本次独立 CA，HTTPS 仅绑定 `127.0.0.3:57643`，Core API 到 `127.0.0.1:57680`，Web 使用同一 HTTPS Origin。沿用 2.0 邮箱网关规则，剥离客户端传入的 `X-Aether-Client-IP` 和 `X-Aether-Registration-Auth`，按真实环回连接重设来源并注入本次网关文件的密钥，保留 Cookie 和精确 Origin。Web 上游仍使用 `NEXT_PUBLIC_AUTH_MODE=email-cookie`、`NEXT_PUBLIC_PUBLIC_BEARER=0`、`NEXT_PUBLIC_DISABLE_STUDIO=1` 和本次 `CORE_URL=http://127.0.0.1:57680`。证书信任限定于此次浏览器测试配置和隔离客户端。
- 节点现有 `aetherhub_node_local_endpoint` 编译配置绑定 `https://127.0.0.2:56443`。真实 DPAPI 联测需要节点负责人提供绑定 `https://127.0.0.3:57643` 及本次公开 CA 的隔离客户端，保留正式和原 QA 端点。配对入口是 `https://127.0.0.3:57643/?node=pair`。使用独立的客户端数据路径和合成邀请账号。

识别实例时，读取启动器输出里的 `READY instance=...`，再查询直连 Core 的 `GET /healthz`。HTTP 200 的 `X-Aether-Local-Model-Fixture` 必须逐字匹配本次实例 ID。通过本次 CA 验证网关到同一 Core 的 HTTPS 响应头，核对实际监听端口/PID及 `local-model-fixture.exe` 的 SHA-256。Core 会以 `LOCAL MODEL SIMULATION instance=...` 标记启动日志。不可用旧 proof、旧端口或只凭网页显示判定。普通 `cmd/api` 不回送标识，默认模型探测和推理关闭，模拟包不进入常规发布配置。

## 操作样例和错误

1. 用合成邮箱 `operator@example.test` 登录，从 Mailpit 读取验证码。管理员调用 `POST /api/owner/invites`，请求体 `{}`，再用另一个 `@example.test` 邮箱和新邀请码注册。Key、验证码、邀请码和 Cookie 只在本轮测试中使用。
2. 在模型页选 Hops，服务名称填「本机模拟」，输入固定公开的合成 Key `aetherhub-synthetic-model-fixture-v1`。API 是 `POST /api/model-services`，请求 `{"name":"本机模拟","provider_kind":"hops","api_key":"<上述合成 Key>"}`，返回 201 和服务 ID、修订。省略 `base_url`。用 `POST /api/model-services/{id}/connection` 和 `{"revision":1,"consent":true}` 探测，可见 `{"status":"reachable","latency_ms":0,"models":["gpt-fixture","gemini-fixture","claude-fixture","general-fixture"]}`。
3. 选取型号并保存。各型号分别归入 GPT、Gemini、Claude 与通用助手。以 GPT 为例，使用真实模型 ID 和最终修订向 `POST /api/model-inference` 提交 `{"purpose":"chat","model_service":{"scope":"personal","service_id":"<服务 ID>","model_id":"<模型 ID>","revision":2},"consent":true,"idempotency_key":"<本次 mi_ 键>","messages":[{"role":"user","content":"合成问候"}]}`。若服务只添加了一个模型，首次修订为 2。返回 200，文字为 `[AetherHub 本机模拟] gpt-fixture · 第 1 轮`，用量按合成计数提供，平台扣点为 0。下一轮携带首轮 `user`、对应 `assistant`、新 `user` 并使用新操作键，得到「第 2 轮」。
4. 最后一条用户消息填 `/fixture-outcome-unknown`，或在模型管理测试中把它作为 `text`。得到 502 `model_inference_outcome_unknown`。用相同操作键只读查询 `GET /api/model-inference/{key}`，得到 `{"status":"unknown","wallet_points_charged":0}`。重发同键返回 409 `model_dispatch_used`，Core 重启后规则相同。QA 验证 Web 在结果未知时不会自动重新发起推理。幂等键格式沿用现有契约，由 `mi_`、12 位 UTC Unix 毫秒十六进制和 36 位随机十六进制组成。
5. 原生通道选 `openai` 并登记 `gpt-fixture`，或选 `gemini` 并登记 `gemini-fixture`。各自探测只返回对应合成型号。浏览器在临时聊天中明确选择来源，可连续提交三轮。第二轮用 `/fixture-long` 生成超过 8 KiB 的回复，第三轮用 `/fixture-follow-up-long` 核对前一轮长回复已随上下文送回。个人来源还可用 `/fixture-long-zh` 和 `/fixture-follow-up-long-zh` 验证恰好 24576 UTF-8 字节的中文长回复。普通 Core 不识别这些夹具指令。
6. 浏览器联调平台计费时，使用同一个合成管理员在平台登记两种原生模型并启用，Key 同上。候选定价使用输入 `100`、输出 `300` minor/千 Token，日请求额度 `20`、日积分额度 `2500` minor。目录在定价后出现。两个新邀请账号分别从 30.00 积分开始，授权每次 `max_charge_minor:1600`，首轮发 GPT `/fixture-billing-5` 或 Gemini `/fixture-billing-035`，分别扣 `500` 和 `35` minor。随后按上条使用英文长回复和固定追问，第二、三轮分别扣 `5` 和 `6`，最终余额 `2489` 和 `2954` minor。英文长回复可在此预算与费率下继续追问。`/fixture-rejected` 检查即时解冻，`/fixture-outcome-unknown` 检查 `pending_review` 和随后 `released`。本机核实期从 105 秒回执等待期结束开始计算。每个账号最多每分钟受理六次，个人三轮与平台三轮用完同一窗口。

| 情况 | HTTP 和错误码 |
| --- | --- |
| 合成 Key 不匹配、预设地址覆盖或请求体无效 | 400 `invalid_model_service_request` |
| 缺少发送确认 | 400 `model_consent_required` |
| 无会话 | 401 |
| Origin 不符 | 403 `origin_forbidden` |
| 越权访问其他账号的模型、状态、收据或平台配置 | 404 |
| 非获准预设出站 | 409 `model_provider_origin_unapproved` |
| 服务修订过时 | 409 `model_revision_conflict` |
| 同一操作键已受理 | 409 `model_dispatch_used` |
| 结果未知 | 502 `model_inference_outcome_unknown` |
| 普通环境未开启推理或探测 | 503 `model_inference_unavailable` / `model_transport_unavailable` |

## 正式模式的固定 IP

`model_services_http.go` 中的 `43.142.18.248` 交给 `NewApprovedSystemHTTPS` 作平台敏感地址保护。开启正式 `system-https-v1` 前，拒绝 CIDR 必须覆盖它，否则 Core 拒绝启动。解析结果含有被拒绝地址时，整个结果集合被拒绝。正式域名变更不会扩大批准的供应商目录，也不会自动把新平台 IP 加到拒绝列表。正式配置审查需要将新平台与运维公网地址纳入拒绝 CIDR，保留已有保护。参见[模型出站契约](../../contracts/model-provider-egress.md)。

## 2026-12-26 验证记录

Windows amd64、Go 1.24.11、PostgreSQL 16.6、Mailpit 1.27.8。普通和带标签的二进制构建、普通 `go test ./...`、带标签的 `go vet ./...`、原生 PG 回归与独立 HTTP 验证通过。隔离启动器关闭了本次进程，所有专用监听端口均已释放。

HTTP 验证覆盖两个邀请码注册账号、Hops 探测、四个型号、多轮、管理页模型测试、未知结果重启后查询与重复拒绝、跨账号及来源校验、退出撤销。验证扫描 PG 和本轮日志中的敏感合成标记，核对加密信封、用量收据和零平台聊天/运行记录。PG 回归另覆盖经合成设备领取和确认聊天写入、Core 只保留主电脑绑定的场景。浏览器 HTTPS、真实 Web 和 Windows DPAPI 的组合属于后续跨端验收。

第二批在同一隔离启动器中新增原生 OpenAI、Gemini 的个人与平台三轮 HTTP 测试，覆盖长回复后的追问、可信用量和两份精确余额。供应商协议另由 Core 的回环 TLS 夹具验证，包含 OpenAI、Gemini、HopsAPI 的头部、路由、用量异常和多轮正文。[协议用例](internal/providernet/native_chat_test.go) · [账务用例](internal/core/model_billing_test.go)。

### 第四批定向验证

在 `services/core` 执行。该命令生成独立 `.aether/local-model-fixture/<instance>/`，编译普通 API 和带标签的夹具，进行本机 HTTP 与 PostgreSQL 回归。

```powershell
$fixtureGo = (Resolve-Path '.aether/toolchain/golang.org/toolchain@v0.0.1-go1.24.11.windows-amd64/bin/go.exe').Path
py -3.10 -B -u test/local_model_fixture.py --batch4 --pg-bin ../../deploy/.aether/postgres/bin --mailpit ../../deploy/.aether/mailpit/mailpit.exe --go $fixtureGo
```

普通 API 首次启动读取到一笔 `pending_review` 合成冻结。停止进程后，测试仅推进该行的到期时间。重启后由普通 API 的生产清理入口退回 600 minor，测试读取回执、余额和实际账本。`ordinary-after-expiry.log` 记录生产清理告警，`go-batch4.log` 记录账务和历史转发用例。此命令与 Deploy `.3` 使用相同的专用端口，应在不同时间运行。

2026-12-27 原生复核退出 0，隔离实例 `f0e0f4255de5cb57585e9d997f4f6608`。普通 API 从 PID 35952 重启为 26268，平台收费关闭，账本由一笔 `freeze 600` 变为一笔 `freeze 600` 和一笔 `release 600`。回执为 `released`，扣款为零，可用余额恢复为 3000 minor。定向 PostgreSQL 用例还验证了取消重叠后按原请求结算一次 35 minor、同键重发被拒绝，以及 18000 和 24576 字节中文与后续短消息的双向转发。24577 字节的请求和详情回执分别返回 `invalid_chat_request` 与 `invalid_chat_result`，重新打开存储后仅有绑定。

同日在 `services/core` 执行以下定向原生供应商协议用例，退出 0。Gemini 回环 TLS 夹具覆盖候选 45 加思考 6 超过 50 的上限、合计恰好为 50，以及缺失用量。

```powershell
& $fixtureGo test -mod=readonly -buildvcs=false -trimpath -count=1 -v ./internal/providernet -run '^(TestNativeChatThreeChannelsLocalTLS|TestGeminiPlatformOutputBoundsLocalTLS)$'
```
