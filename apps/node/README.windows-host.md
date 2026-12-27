# Windows 节点宿主交接

## 配对与凭据

- 默认机器入口为 `https://deepaichain.net`，批准页使用 `guiApprovalURL`。独立联调构建使用 `aetherhub_node_local_endpoint`。模型联测在其基础上显式追加 `aetherhub_node_model_fixture`，绑定 `https://127.0.0.3:57643` 和独立 CA。根证书编译方法见 [固定入口](internal/nodeendpoint/README.md)。
- `guiPairWithPrompt(ctx, name, onPrompt)` 在核验 Core 回执后发布 `PairingPrompt{UserCode, ExpiresAt, LocalDeadline}`。倒计时与复制/打开动作均以 `LocalDeadline` 为准。UI 只打开 `guiApprovalURL`。配对返回成功才代表新凭据已经写入。取消、过期或未知回执用网页设备列表核对。旧的 `guiPair`、`pairWithCode` 继续接受短码回调。
- `guiLocalStatus()` 提供现有配对状态。`guiNeedsRePair()` 提示用户升级后重新授权。本机旧 `node-auth.v1` 原样保留。新文件为绑定固定 Origin 和设备配置目录的 `node-auth.v2`。本地入口使用独立的 `V2LocalEndpoint` 设备目录和生命周期锁。模型联测的凭据、锁与档案目录按公开 CA 分隔。默认构建沿用安装器现有的生命周期锁目录。
- `guiLogout` 先请求服务端撤销，确认后清除新凭据。`guiForgetLocal` 仅供已有的独立本机凭据清除动作。这两个动作、重新配对及取消主电脑都保留本机聊天存档。配对或凭据清除完成后，本机聊天同意回到关闭。

## 运行与状态

`desktopNode.SetChatEnabled(ctx, enabled)` 只改变当前进程的聊天同意。启用后仍需用户手动上线，并由网页选择主电脑。`guiRunWithOptions(ctx, reportWriter, storageOnly)` 是阻塞式运行入口。`storageOnly=true` 仅上报聊天能力，全程不探测 CUDA、不领取 CPU 或 GPU 任务。普通模式沿用基础版 CPU 门禁或 CUDA 配置的库存、探测和清理门禁，聊天同意可与已获准的计算并行。当前 Win32 页面仍使用原动作和托盘流程。

`desktopNode.Status()` 可直接查询。`desktopNode.Watch(ctx, emit)` 是单订阅者的合并更新回调，在调用方协程发布。`emit` 应将快照交给 UI 消息队列。`Running`、`Online`、`Primary` 和 `Chat` 可独立展示。`OnlineUntil` 采用本机 15 秒心跳间隔加 8 秒请求上限，再与设备授权期取最早值。`ChatAvailable` 表示已确认主电脑、已打开该账号存档且桥接可工作。`ChatWaitingHeartbeat`、`ChatNotPrimary`、`ChatBindingRejected`、`ChatOpening`、`ChatUnavailable` 分别对应待心跳、待网页选择、绑定校验失败、打开存档、桥接或存档不可用。CPU/GPU 自检继续使用现有入口。状态对象没有设备令牌、账号标识或聊天内容。

`SetChatEnabled(ctx, false)` 立即撤下本机访问许可、取消轮询并等待桥接退出。取消 `guiRunWithOptions` 的上下文同时停止计算和聊天。等待运行入口返回后更新托盘状态。状态快照以 `Paused` 和 `PauseConfirmed` 分别显示本机已停和远端确认。聊天授权失效时需要下一次有效心跳才能重新启动桥接。对同一设备首次使用的稳定账号，按当前环境和设备 ID 写入 DPAPI 保护的本机绑定；发现变化时该设备的聊天保持关闭，重新授权后用新凭据核对身份。

### 接线示例

```go
// UI 按钮将以下调用交给宿主操作协程。
if err := guiPairWithPrompt(pairCtx, name, func(prompt PairingPrompt) {
    postToUI(prompt)
}); err != nil {
    return err
}
// 用户独立同意存储，用户手动启动。
if err := desktopNode.SetChatEnabled(actionCtx, true); err != nil {
    return err
}
go desktopNode.Watch(windowCtx, func(s NodeStatus) { postToUI(s) })
runCtx, pause := context.WithCancel(windowCtx)
go func() { postToUI(guiRunWithOptions(runCtx, nil, true)) }()
// 暂停或退出窗口时调用 pause()，等运行完成事件。
```

## 本机存档与回滚

默认基础版和 CUDA 版按稳定账号共用格式 1 的 Windows DPAPI 存档。本地入口构建及旧独立 CUDA 本地测试构建各自使用专门的聊天目录。保留已有文件，原机以同一账号重配可重新打开历史。

`guiClearChatHistory(ctx, true)` 只接收本机单独确认的清除动作。要求该设备仍持有已核对的凭据、当前进程已确认过存档账号、运行已结束且开关已关闭。确认界面应明确清除该账号在本机的所有助手对话和操作回执。聊天协议只有单会话操作，没有全量清档路由。

运行回滚时先关存储或暂停节点，等待桥接退出。后续上线的计算模式会通过新的心跳撤下存储能力。保留设备文件、账号绑定及历史目录，无数据迁移须逆转。恢复支持格式 1 的客户端后，通过同一账号的新有效心跳重新打开原机历史。不同构建环境的凭据与历史应各自在自己的目录中保留。

## 浏览器与原生 CPU 节点交接

工部尚书负责客户端构建、运行与本机证据。礼部尚书负责 Web、合成账号和浏览器记录。使用同一轮新鲜实例证明、独立测试浏览器资料、合成账号及干净的 Windows 标准用户或测试 VM。DPAPI 选用当前 Windows 用户，聊天使用该用户的系统已知文件夹，单独覆盖 `LOCALAPPDATA` 只能改 CLI 凭据位置。保留原机测试用户、已知文件夹和会话状态用于进程重启检查。

从 `apps/node` 执行以下模型夹具构建。普通 `.2` 联调改为读取 `v2-parallel-native` 的证明，将标签改成 `aetherhub_node_local_endpoint`，链接符号改成 `localRootPEMBase64`，并给二进制另取名称。批准的 CA 必须来自对应实例，记录签发者、指纹及监听 PID。证书变化后重新构建。

```powershell
$fixtureProof = Get-Content '../../deploy/.aether/v2-model-fixture/e2e-instance.json' -Raw | ConvertFrom-Json
if ($fixtureProof.origin -ne 'https://127.0.0.3:57643' -or
    [DateTimeOffset]::Parse($fixtureProof.expires_at) -le [DateTimeOffset]::UtcNow) { throw '需要当前模型夹具实例证明' }
$fixtureDir = (New-Item -ItemType Directory -Force '.aether/v2-browser-node').FullName
$goExe = (Resolve-Path '../../services/core/.aether/toolchain/golang.org/toolchain@v0.0.1-go1.24.11.windows-amd64/bin/go.exe').Path
$root64 = [Convert]::ToBase64String([IO.File]::ReadAllBytes($fixtureProof.ca_file))
$env:GOFLAGS = ''
$env:GOTOOLCHAIN = 'local'
$env:GOPROXY = 'off'
$env:GOSUMDB = 'off'
$env:GOWORK = 'off'
$env:GOENV = 'off'
$env:GOTELEMETRY = 'off'
$env:CGO_ENABLED = '0'
$env:GOOS = 'windows'
$env:GOARCH = 'amd64'
$env:GOCACHE = (New-Item -ItemType Directory -Force (Join-Path $fixtureDir 'cache')).FullName
$env:GOTMPDIR = (New-Item -ItemType Directory -Force (Join-Path $fixtureDir 'tmp')).FullName
$env:GOPATH = Join-Path $fixtureDir 'gopath'
$env:GOMODCACHE = Join-Path $fixtureDir 'mod'
$env:GOTELEMETRYDIR = Join-Path $fixtureDir 'telemetry'
$env:TEST_TELEMETRY_DIR = $env:GOTELEMETRYDIR
$env:TMP = $env:GOTMPDIR
$env:TEMP = $env:GOTMPDIR
$fixtureNode = Join-Path $fixtureDir 'DO-NOT-DISTRIBUTE-node-v2-model.exe'
& $goExe build -trimpath -buildvcs=false '-tags=aetherhub_node_local_endpoint,aetherhub_node_model_fixture' `
    -ldflags "-X aetherhub/node/internal/nodeendpoint.modelFixtureRootPEMBase64=$root64" -o $fixtureNode .
if ($LASTEXITCODE -ne 0) { throw 'Node 构建失败' }
& $fixtureNode selftest
Get-FileHash -Algorithm SHA256 -LiteralPath $fixtureNode
```

1. 运行 `& $fixtureNode pair --name 'CPU fixture workstation'`。浏览器用同一个 HTTPS Origin 登录合成账号，打开 `/?node=pair`，核对并批准本次短码。Node 完成配对后运行 `& $fixtureNode run --cpu-only --chat-history`。此模式只通告固定 CPU 任务和当前进程用户启用的聊天能力，跳过 CUDA 探测。纯计算使用 `run --cpu-only`，仅历史使用 `run --storage-only`。
2. 网页确认设备在线并设为主电脑。提交固定摘要 `POST /api/nodes/{id}/tasks`，带新的 `Idempotency-Key`，请求 `{"kind":"cpu-summary-v1","text":"收集反馈。整理发版事项。"}`。201 返回 `id`，从 `GET /api/nodes/{id}/tasks` 找该任务并观察到 `SUCCEEDED`。浏览器的 `id` 和 Node 的 `CPU task claimed`、`CPU task receipt` ID 应一致。以 `{"kind":"cpu-render-v1"}` 验证 160×90 PNG。使用单独任务测试 `POST /api/nodes/{id}/tasks/{task_id}/cancel {}`。排队取消为 `CANCELED`，已领取任务转为 `RECONCILING` 并禁止新的成功回执。另一账号读设备任务或对应聊天时应得到 404 或主电脑未设置状态。更多请求和状态见 [节点协议](../../contracts/nodes.md)。
3. Core 和 Node 的 24 KiB 上限同时生效后，追加 18,000 和 24,576 UTF-8 字节的合成中文回复，再追加一轮短问答。记录会话 ID、版本和正文长度。按 `Ctrl+C` 停止，Node 报告服务器是否确认暂停。用同一测试 Windows 用户及账号再启动同一个 EXE 并重新启用聊天。在新心跳后重新打开会话，按序逐字比对长回复和短问答。此结果证明进程重启恢复。整台测试设备重启的验收需要重启后复查同一资料及账号。
4. 用隔离测试端断开进程连接，待网页显示离线或进程因传输错误退出后再手动启动，等待新心跳。原任务保留原 ID 与状态，重连后提交新任务查新 ID 和回执。已领取的未知任务仅查询原状态。网页 `POST /api/nodes/{id}/revoke {}` 返回 204 后，确认旧凭据无法继续心跳和领取，聊天归档仍在原测试用户的隔离目录。

### 礼部浏览器驱动交接

现有入口在 [`tests/e2e/path-b-browser.mjs`](../../tests/e2e/path-b-browser.mjs)，调用为 `runBrowserPath(env, browser, { handoff, scenario })`，`scenario === 'full'` 才执行暂停、掉线重连和换机。`env` 来自 [`modelEnvironment(marker)`](../../tests/e2e/path-b-profile.mjs)，浏览器来自 [`launch(env, { modelFixture: true })`](../../tests/e2e/chromium.mjs)。`handoff(action, name)` 的已有动作是 `pair`、`without-consent`、`enable`、`pause`、`disconnect`。`pair` 让本机 CLI 继续等待，并通过当前调用返回短码供浏览器批准。其余动作依次接 `run --cpu-only`、`run --cpu-only --chat-history`、向该子进程发送正常停止信号，以及只断开该测试进程。重连再次调用 `enable`。原设备的恢复使用同一 Windows 测试资料，替换设备使用独立 Windows 测试资料和系统已知文件夹。

部署启动器当前把 `.3` 工件放在 `deploy/.aether/v2-model-fixture/run-<instance>/`，证明使用 `core_build.exe`，数据库角色由独立启动参数确定。浏览器的现行 `path-b-profile.mjs` 固定核对 `local-dev/`、`core_build.executable` 和 `database.role`，需与本轮证明格式对齐后才能接入驱动。`deploy` 没有第二套 `runBrowserPath` 调用入口。节点证据以新旧进程 PID / 启动时间、EXE 摘要、浏览器任务 `id` 和控制台 `CPU task claimed` / `CPU task receipt` 为准，记录时省略短码、凭据、中文正文及存档路径。已有驱动可完成配对和重连后的聊天读取，CPU 任务领取与进程身份由原生侧记录并与浏览器结果对照。

## 验证范围

在 `apps/node` 使用 Windows amd64 Go 1.24.11，关闭 Go 网络解析与工具链下载，把临时目录、Go 缓存及 EXE 指向本目录下独立的 `.aether` 子目录。运行：

- `go test -count=1 -timeout=120s . ./internal/nodeendpoint ./internal/chatbridge ./internal/chathistory`
- `go test -count=1 -timeout=120s -tags aetherhub_node_local_endpoint . ./internal/nodeendpoint ./internal/chatbridge ./internal/chathistory`
- `go test -count=1 -timeout=120s -tags aetherhub_node_gui .`
- `go test -count=1 -timeout=120s -tags aetherhub_node_gui,aetherhub_node_internal_cuda .`
- `go test -count=1 -timeout=120s -tags aetherhub_node_gui,aetherhub_node_internal_cuda,aetherhub_node_cuda_local_test .`
- `go vet . ./internal/nodeendpoint ./internal/chatbridge ./internal/chathistory`

独立本地构建测试仅使用合成公开根证书，证书私钥不落盘。验证使用请求夹具、独立回环端口及临时 NTFS 存档。正式签名、安装包、真实 Caddy 和 NVIDIA 联调另有验收范围。

第三批使用 Windows amd64、Go 1.24.11 及本目录的离线缓存。`TestBaseFixedTaskReceiptsAndCancellation` 验证固定摘要、PNG、已撤销租约和错误回执 ID。`TestTaskClaimNoReplayOnUnknownCompletion` 验证未知回执只提交一次。默认原生 EXE、嵌入本轮公开 CA 的 `.3` EXE 构建与 `selftest` 均退出 0。空测试资料执行 `run --cpu-only --chat-history`，因缺少凭据退出 2。`run --cpu-only --storage-only` 因参数冲突退出 2。`.3` 产物位于 `.aether/sol-data-verify/DO-NOT-DISTRIBUTE-v2-cpu-model-fixture.exe`，使用本轮已停止实例的 CA。整机重启验收及真实浏览器与节点配对由后续同轮测试完成。

24 KiB 补测通过三个独立 Windows 子进程，分别写入 16,384 字节格式 1 历史、追加 18,000 和 24,576 字节中文长回复并写入短轮、重开并逐字核对所有消息。确认超限追加整批拒绝、原写入回执可原样重放、另一账号和助手无法读取。转义密集的详情分页验证 `next_cursor` 连续无缺失，Node 桥接测试验证 24,576 字节接受、24,577 字节返回固定失败且跳过存储。受影响的宿主接线、`go vet`、默认与 `.3` EXE 构建及 `selftest` 通过。`.3` 合成证书产物 SHA-256 为 `b11dd6668bf6c4892348916723a97d9b92855d6d72d5e1c11b20a8ce49b1fe96`。
