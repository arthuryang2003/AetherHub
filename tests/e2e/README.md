# AetherHub 2.0 内测验收

在 `tests/e2e` 目录运行。脚本使用 Node.js 22 自带模块。浏览器用例使用本机 Chrome、Edge 或 Chromium，也支持用 `AETHER_E2E_CHROME` 指定本机可执行文件。自测使用本机 OpenSSL 生成短期证书。

## 脚本自测

```powershell
Get-ChildItem -File -Filter '*.mjs' | ForEach-Object { node --check $_.Name; if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE } }
node --test selftest.mjs p34.selftest.mjs path-b-lifecycle.selftest.mjs
```

合成用例验证实例字段、TCP 审计解析、SMTP 域限制探针、邀请码断言和历史分页。实际 Chromium 连接随机回环端口上的临时 HTTPS 夹具，验证回执丢失恢复及出站阻断。夹具结果计入脚本自测。

.3 浏览器驱动将每台设备的 CLI 凭据和运行锁放在本轮独立的 `.local/native-*` 下。DPAPI 和聊天归档仍使用 Windows 当前用户及系统已知文件夹，只有经过确认的独立标准测试用户或 VM 可运行原生配对。单独修改 `LOCALAPPDATA` 无法隔离这些资料。

浏览器测试输出写入 `.local/`。邀请码、验证码、Cookie、设备凭据和原始响应体在内存中处理，报告和截图不记录这些值。正式视觉截图保存在 `.local/visual-*/`，只拍摄关闭登录弹窗后的页面。临时 Chromium 配置和自测证书随运行清理。

### 暂停与断联

单独执行 `node --test path-b-lifecycle.selftest.mjs`，用 Node 子进程模拟客户端协议。自测不连接 Core，不启动原生节点，不证明实机恢复。实际路径 B 在 `--scenario full` 中执行以下检查。

1. 浏览器批准后，等待配对进程报告已保存并正常退出，再运行同一份经摘要核验的 EXE。首个心跳确认所需能力，重启须有不同的新旧 PID。第二轮用 `/fixture-long-zh` 验证 24 KiB 回复，第三轮跨窗口追问，重启后逐字核对。
2. 原进程在线时，用同一凭据运行 `pause`。命令确认、工作进程报告暂停并正常退出、同一主电脑 API 返回 `paused` 三者均须满足。重新启用后等首个心跳和 `available`。
3. 断联时只强制结束本轮工作进程，不调用暂停。按服务端最后心跳起算 45 秒自然过期，轮询同一设备直至 `offline`，期间见到 `paused` 即失败。恢复后再验证临时对话和手动保存。
4. 单设备命令不验证换机。第二台设备要有独立 Windows 测试资料，仅提供另一个 EXE 文件名不能证明隔离。

在 `tests/e2e` 运行 `node --test path-b-lifecycle.selftest.mjs`，用合成子进程、控件和事件检查驱动。正式 full 需要已授权的隔离用户。临时对话按以下顺序核验。

1. 窗口 A 保留连续事件记录。进入临时模式前划定边界，从未知结果推理开始到边界前只允许一次推理 POST、一次原操作的只读 GET，且无归档写入。从边界到关闭只允许一次临时推理，不允许查询回执或写入归档。关闭后和流程末尾复核两段。
2. 窗口 B 恢复时核实原节点 available，点击“刷新主电脑”并检查新 GET 和 200 回应。状态栏仍显示“临时聊天（仅本页保留）”，出现手动保存按钮。确认前不允许归档写入，确认后只允许创建一次、追加一次。跨窗口重读后再次核对写入和推理次数。
3. 在独立标签打开 GPT 历史抽屉。每次点选会话前先刷新，等待完整列表请求成功、控件可用，逐页与同一主电脑的只读列表比对。原会话须唯一且 ID 不变。保存前两条临时标题均为零，保存后放弃的标题仍为零，保留的标题恰好一条且 ID 与保存回执一致。再点选并逐字核对消息，切换助手返回后重读原会话。抽屉已卸载、只有侧栏请求或仍在显示旧列表时，不能判定未存档。

## 本地正式联调

使用 [Windows 原生隔离配置](../../deploy/README.v2-local.md) 的 `up` 模式。本套件只读 `deploy/.aether/v2-parallel-native/e2e-instance.json`、当前实例公共 CA 和 PostgreSQL PID 文件。预检核验 32 位十六进制实例标识及短期有效期、固定回环入口、PostgreSQL 标识、启动器进程、服务监听 PID、TLS、Mailpit SMTP 收件人域和 Core 能力。Web 用例同时要求证明记录 Web 回环监听。实例标记与随机批次共同生成唯一的 `@example.test` 测试地址。实例证明的新鲜度指当前启动和监听归属，数据库是否为空需单独取证。

脚本以 Windows TCP 监听表确认所列端口只绑定回环，以开始和结束两次 TCP 快照检查所列 PID 当时的非回环对端。SMTP 探针只交换控制命令，检查 `@example.test` 可用以及 `@outside.invalid` 被拒。浏览器另外检查实际 CDP 和拒绝代理计数。持续服务端出站、短时 TCP、UDP、子进程、真实邮件及支付审计单列未验证。

```powershell
node api.mjs
node browser.mjs --instance $approvedInstance
node browser.mjs market --instance $approvedInstance
node browser.mjs workflows --instance $approvedInstance
# 使用关闭注册的隔离实例
node api.mjs registration-closed
# 专用开启注册实例，保留现场超过 24 小时
node api.mjs invite-expiry
```

开启注册表示允许邀请注册。脚本用 `operator@example.test` 从 Mailpit 收码，登录后通过 `POST /api/owner/invites` 签发 24 小时、单次使用的邀请码。Core 当前限制同一入口来源每十分钟三次发码。正常 API/UI 发码遇到限流时按真实 `Retry-After` 等待，专门的单邮箱冷却测试宜从没有其他发码的实例开始。自然过期用例使用本轮签发的真实邀请码，在同一实例持续运行至到期，邀请码始终留在内存中。到期后才申请新的邮箱验证码，验证过期码返回 `400 invalid_invite`，同一邮箱挑战换用有效邀请码可注册并只获得一笔 30 点。

| 入口 | 关键断言 |
| --- | --- |
| API 开启注册 | 旧密码注册和登录禁用。验证码优先校验。新邮件无邀为 `400 invite_required`，错邀、已用为 `400 invalid_invite`，不发会话；原验证码补填可继续。 |
| API 并发 | 同一邮箱验证码和同一邀请并发 20 次，1 个 200、19 个 `409 challenge_used`，只收到一个有效 Cookie、一次初始 30 点。两邮箱争用一个邀请，1 个 200、1 个 `400 invalid_invite`，失败邮箱用原验证码和新邀请创建独立账号。 |
| API 已有身份 | 管理员无邀登录，已有普通账号无邀重登历史；已有管理员和普通账号传入的有效邀请仍可被随后新邮箱使用。匿名或普通账号不能签发邀请。 |
| API 关闭注册 | 已知管理员和新邮箱都得到同一 202 响应结构和固定字段，挑战 ID 各自独立；仅管理员邮箱可收信并登录，管理员签发新邀请返回 503。 |
| Windows 匿名访问 | 公共目录只返回空列表和内测标志；安装包、条款和同意均返回 401，无安装器字节、下载头或版本元数据。网页展示内测说明和登录操作。 |
| 普通任务 API 回归 | 五次验证码错误锁定、冷却、Cookie 续期与撤销、`livetalking` 推荐、跨账号模型/设备/钱包/历史隔离、三项免费平台 CPU 应用（商品文案、CSV 分析、知识检索）真实输出且余额保持 30、原幂等键查回、重登历史和带真实数据的游标翻页。 |
| 聊天 API 边界 | 原始无 `assistant` 的旧 POST 和带 `assistant` 的旧会话及消息载荷返回 `400 invalid_chat_request`，旧代理路由返回 404。主电脑查询公布 `X-Chat-Primary-Device: required`，未绑定时当前列表及创建返回 `409 chat_primary_required`。校验任务列表与积分钱包保持一致。 |
| 浏览器回归 | 邀请注册与原操作恢复、粘贴归一化、倒计时、刷新与多标签、`/dashboard` 主输入模型选择器不自动选收费模型、免费 CPU 商品文案（余额保持 30）、复制、设备配对与本地摘要入口、退出撤销双标签、重登历史、回执丢失后按原幂等键查询且零扣费、市场返回与视觉四视口。 |
| 浏览器工作流回归 | `node browser.mjs workflows` 使用独立的新邀请账号，验证 CSV 与知识表单的专用字段、缺原文时阻止提交、500 行 CSV 报告、知识原文前导空行与出处行号，以及商品主题 120/121 Unicode 码点边界。成功时验证真实输出、零扣费（余额不变）和原样历史，历史读取不扣点。 |

### 市场返回定向复验

在干净检出按 [离线手册](../../deploy/README.v2-local.md) 准备锁定包、Go 离线代理、Agents 和回环工具，设置本地 Python 3.10 绝对路径到 `AETHER_V2_PYTHON`。在 `apps/web` 设置 `NEXT_PUBLIC_AUTH_MODE=email-cookie`、`NEXT_PUBLIC_PUBLIC_BEARER=0`、`NEXT_PUBLIC_DISABLE_STUDIO=1`、`CORE_URL=http://127.0.0.1:56880`、`NEXT_TELEMETRY_DISABLED=1` 和 `AETHER_WEB_DIST_DIR=.next-v2-parallel-native`，离线安装后执行 `npm.cmd run build`，同一环境启动 `node node_modules/next/dist/bin/next start -H 127.0.0.1 -p 56881`。从仓库根目录执行 `deploy/Start-AetherHubV2Local.ps1 -Action up -WebPid $webListenerPid`，使用实际监听 PID。进入 `tests/e2e` 后，从本轮证明读取实例。

```powershell
$approvedInstance = (Get-Content -Raw -LiteralPath ../../deploy/.aether/v2-parallel-native/e2e-instance.json | ConvertFrom-Json).instance
node browser.mjs market --instance $approvedInstance
```

定向入口保留邀请登录、刷新、第二标签、四视口和应用推荐，再以 390×320 检查市场。依次覆盖自然加载、会话先到、目录先到。后两种只在当前标签暂缓交付实际响应，不改请求、响应体或服务端时钟。目录先到时检查身份恢复期间没有可编辑的临时筛选器。重绘后核对搜索词、分类和唯一的商品文案卡片。进入详情并点返回市场，滚动位置必须非零，和滚到底时、实际点击时两次记录的偏差均不超过 4 px。诊断只输出时序、布尔值与位置。完整 `browser.mjs` 保留自然加载和后续任务回归。各次启动遵守真实发码窗口，结束后用启动器 stop，关闭本轮 Web。

## 路径区分与后续真实跨端条件

- **普通隔离路径（`api.mjs` / `browser.mjs` / `p34.mjs`）**：使用 `127.0.0.2:56443` + Mailpit + 独立 PG + Python Agents，模型出站与推理默认关闭（`model_service_transport_enabled: false`, `model_service_inference_enabled: false`），验证邀请制注册、会话/跨账号隔离、三项免费平台 CPU 应用、设备配对入口和 `chat-history-v1` 历史恢复协议。
- **路径 B 模型夹具路径（`path-b-browser.mjs` + `services/core/LOCAL_MODEL_FIXTURE.md` + `apps/node/README.windows-host.md`）**：使用 `127.0.0.3:57643` + `deploy/.aether/v2-model-fixture/run-<instance>/` + `local-model-fixture.exe` + 原生 Windows Node EXE，严格校验实例证明中的 PID、`run-<instance>` 路径、`core_build.exe`、`core_sha256`、`ca_sha256`、`database.role` 与隔离配置。统一执行入口：
  ```powershell
  node path-b-browser.mjs --instance $approvedInstance --node-exe ..\..\apps\node\.aether\v2-browser-node\DO-NOT-DISTRIBUTE-node-v2-model.exe --scenario full
  ```
  验证浏览器配对、由浏览器发起真实 `cpu-summary-v1` 任务并比对浏览器任务 ID / API / 原生节点 `CPU task claimed` 与 `CPU task receipt` 日志、多轮对话与 24 KiB 主电脑存储、原生进程重启恢复（新旧 PID 不同且历史完整恢复）、暂停/掉线/临时聊天手动保存以及未知回执只读查询。
- **后续真实跨端联调所需条件**：需待 Core、Deploy 隔离启动器及 Windows 节点（绑定对应 HTTPS Origin 与本次 CA）就绪后，由队长指定唯一跨端执行者启动；禁止在无独立实例证明或共用环境直接执行真实外发或跨端测试。

两个浏览器入口的 `$approvedInstance` 是队长认可的实例证明中 `instance` 字段，要求证明包含当前 `56881` Web 监听。也可使用 `--web-profile $managedBasename` 消费 Web 席位已运行并批准的项目受管实例。命名、端口及核验条件见联合验收说明。工作流回归与普通浏览器路径分别使用合成账号。三项 CPU 应用提交预算和实际花费均为零，余额及可用额保持 30 点，冻结为零，流水只含初始发放。同一隔离库的发码限额在重启后保留，运行 API 或浏览器套件前按服务返回的 `Retry-After` 留出窗口。[P3/P4 联合验收](P34-acceptance.md)

此前真实定点复验覆盖了旧聊天路径。完整 `node api.mjs` 需待共享网关与主电脑请求头契约就绪后复跑，夹具自测和定点日志各自单列。

隔离实例未配置获准安装包时，匿名拒绝可验证，已获资格账号的包、条款与同意闭环单列未验证。短期自测没有等待真实邀请到期。失败释放冻结和重启后的验证码锁定由隔离启动器 `verify` 的独立故障用例覆盖。数据库中的账号/会话行数、历史同时间戳的真实数据、聊天落盘审计和主电脑无设备分支需要各自的隔离取证。基础版、CUDA、NVIDIA 和实际音视频需要对应的获准 Windows 候选及独立实机用例。
