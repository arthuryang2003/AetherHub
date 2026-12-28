# AetherHub｜2.0 本地离线候选

当前开发入口为 `main` 分支。请复用现有工作区。上海 IP 内测的验证方法与回退版本见 [Agent 接手指南](docs/ip-handoff.md)。本机的交接记录、历史方案和专用客户端保存在 Git 忽略的 `本地资料/` 目录。

上海公网 IP 内测使用独立数据库和 Windows 客户端。首页点「登录 / 注册」，新用户填邮箱和一次性邀请码，已有账号只填邮箱。见 [IP 内测说明](deploy/v2/README.md#公网-ip-内测)。普通域名客户端不会自动切换入口。

**文档入口：** [开发规范](AGENTS.md) · [产品定义](PROJECT.md) · [系统架构](ARCHITECTURE.md) · [当前进度](PROGRESS.md) · [文档索引](docs/README.md)

服务器端复测见 [2.0 隔离验收](deploy/v2/README.md)。本地模拟收信和腾讯云真实邮件联调使用两个独立的部署项目。新主机使用[独立域名部署包](deploy/v2/README.md#生产发布)。客户端分发和公网切换需单独核验。

## Windows 离线启动

**v2.0.0-alpha.1 尚未发布，用户未验收。** 先从普通 `.2` 环境体验邀请注册、应用市场、免费 CPU 任务与历史。无需 GPU、设备配对、真实邮箱或模型密钥。下方的 `scripts/dev.ps1`、Compose 和固定演示账号只适用于旧原型。

### 准备离线输入

交付内容是源码、锁文件、[装配脚本](deploy/prepare-v2-offline.py)和启动器。**仅有 Git 检出无法离线安装。** 在隔离的 Windows x64 测试环境中准备短、全 ASCII、可写的干净检出，使用三个 PowerShell 窗口，均从同一仓库根目录开始。只允许本机回环，使用合成资料。不要复制其他实例的运行目录、数据库、凭据、虚拟环境或 `node_modules`。

在窗口 A 按[离线启动前](deploy/README.v2-local.md#离线启动前)核对 Node.js 22、npm 10、Python 3.10、Agents 用 Python 3.9.12、Chrome 或 Edge，另备已核准的 PostgreSQL、Mailpit、Caddy、Go 分发包、Go 模块、Agents 包和 npm 缓存。执行手册中[干净检出装配](deploy/README.v2-local.md#在干净检出中装配已核准的依赖)的完整命令块，直至锁定的 Web 依赖离线安装成功。缺包、摘要不符或目录冲突时停止，不切换到联网安装。

### 构建并启动 Web

继续在窗口 A 执行。构建和运行保持同一配置，Core 上游是 56880，Web 只监听 56881。记下命令打印的 PowerShell 进程号，保持窗口运行。

```powershell
$env:NEXT_PUBLIC_AUTH_MODE = 'email-cookie'
$env:NEXT_PUBLIC_PUBLIC_BEARER = '0'
$env:NEXT_PUBLIC_DISABLE_STUDIO = '1'
$env:CORE_URL = 'http://127.0.0.1:56880'
$env:NEXT_TELEMETRY_DISABLED = '1'
$env:AETHER_WEB_DIST_DIR = '.next-v2-parallel-native'
Set-Location -LiteralPath apps/web
npm.cmd run build
if ($LASTEXITCODE) { throw 'Web build failed' }
Write-Output "Web shell PID = $PID"
node node_modules/next/dist/bin/next start -H 127.0.0.1 -p 56881
```

### 核实监听并启动普通环境

等 Web 就绪后，在窗口 B 指定同一个 Python 3.10 可执行文件。输入窗口 A 的 PowerShell 进程号仅用于核对归属，传给启动器的是实际监听的 Node 进程号。若端口被占用或归属不符，先停止启动并排查，不接管其他实例。

```powershell
$env:AETHER_V2_PYTHON = Read-Host 'Absolute path to Python 3.10 python.exe'
$webShell = [int](Read-Host 'Web shell PID from window A')
$listeners = @(Get-NetTCPConnection -State Listen -LocalPort 56881 -ErrorAction Stop)
if ($listeners.Count -ne 1 -or $listeners[0].LocalAddress -ne '127.0.0.1') { throw 'Unexpected Web listener' }
$webListenerPid = $listeners[0].OwningProcess
$webProcess = Get-CimInstance Win32_Process -Filter "ProcessId = $webListenerPid"
if ($webProcess.Name -ne 'node.exe' -or $webProcess.ParentProcessId -ne $webShell) { throw 'Wrong Web owner' }
.\deploy\Start-AetherHubV2Local.ps1 -Action up -WebPid $webListenerPid
```

等窗口 B 输出 `READY`。浏览器唯一入口是 `https://127.0.0.2:56443`。不要直连 Web 上游登录。启动器核对监听、HTTPS 和本地依赖后发布短期实例证明。普通环境使用独立的 `local-dev` 数据，重启会保留历史。

### 邀请登录与免费 CPU 应用

建议先在窗口 C 运行已有的[浏览器工作流](tests/e2e/README.md#本地正式联调)。它读取当前证明，用本轮 CA 校验 HTTPS 并固定服务器公钥，在临时浏览器里自动完成合成邀请注册和三项免费任务，无需修改系统证书信任。

```powershell
$proofPath = 'deploy/.aether/v2-parallel-native/e2e-instance.json'
$proof = Get-Content -LiteralPath $proofPath -Raw -Encoding UTF8 | ConvertFrom-Json
if ($proof.origin -ne 'https://127.0.0.2:56443' -or !$proof.pids.web) { throw 'Missing local Web proof' }
$approvedInstance = $proof.instance
Push-Location -LiteralPath tests/e2e
try { node browser.mjs workflows --instance $approvedInstance } finally { Pop-Location }
if ($LASTEXITCODE) { throw 'Offline browser workflow failed' }
```

也可在能验证本轮 CA 的隔离浏览器中手动体验。遇到证书错误请停止，按[联调手册](deploy/README.v2-local.md#联调)核对 CA 和入口，勿忽略告警。

1. 用合成管理员 `operator@example.test` 登录，在本机 Mailpit（`http://127.0.0.1:56825`）收验证码。进入「积分与账单」点「签发邀请码」，仅供本次注册使用。退出管理员会话。
2. 换一个全新的 `@example.test` 地址，在 Mailpit 收码并填写一次性邀请码。已有账号重新登录只需邮箱验证码。邀请码有效期 24 小时。每个来源每十分钟最多发码三次，自动和手动操作共享额度，限流时按 `Retry-After` 等待。
3. 在市场打开「商品文案助手」并填写合成商品描述。进入「CSV 数据洞察」填写分析主题并粘贴带表头的 CSV。进入「知识检索摘要」填写问题并粘贴包含答案的原文。每次核对「免费执行」「不冻结也不扣除积分」再确认。检查任务结果、历史详情及钱包，余额和可用额应保持不变。仅使用合成内容，勿保存验证码、邀请码或 Cookie。

### 停服及独立场景

在窗口 C 执行以下命令。等窗口 B 确认服务退出并撤下证明，再在窗口 A 用 `Ctrl+C` 停止自己启动的 Web。关闭临时浏览器，运行资料留在隔离环境内。

```powershell
$env:AETHER_V2_PYTHON = Read-Host 'Absolute path to Python 3.10 python.exe'
.\deploy\Start-AetherHubV2Local.ps1 -Action stop
```

**可选的 `.3` 环境** 使用[独立模型夹具](deploy/README.v2-local.md#3-模型与-windows-节点联验)、另一套端口、构建、数据库和 CA。模型响应和计费均为合成。原生 Path B 还需获准的独立 Windows 标准测试用户或测试 VM、[绑定本轮 CA 的专用节点构建](apps/node/README.windows-host.md#浏览器与原生-cpu-节点交接)、配对和单独的聊天存储同意。仅修改 `LOCALAPPDATA` 无法隔离 DPAPI。原生全链路、真实模型、下载及 GPU 均不在上述步骤内。

## 历史发布与接手边界

以下保留先前版本与架构记录，不代表 2.0 的当前部署状态。离线体验到上一步结束。

[公网入口](https://43.142.18.248:18443/) 在本次只读核验时运行 `3696fe37fa7b5e6d`，HTTPS 加载正常，登录与注册入口可见；本次未创建公网测试账号。`7e88ef48280cb7c7` 是仅账号首发候选，使用原数据库并追加迁移 8–10；隔离验收不等于上线。发布管理员应使用现有受保护的审批、发布锁、备份和应用回滚流程，仅对批准的冻结镜像和配置切换。仓库中的候选脚本、文档和已通过的隔离 QA 均不是批准，不应从当前业务分支重建被冻结的镜像。

个人 HopsAPI、最终 Windows GPU 下载、正式设备调度及真实 LiveTalking 音视频仍未在公网通过组合验收。模型链路的本地候选和启用门槛见 [模型出站中继](deploy/README.model-egress-relay-candidate.md)；内部 CUDA 包不是公开下载件。合成测试、旧内部 RTX 测试和浏览器模拟均不算最终实装。Windows 候选可用 [v2 离线校验](deploy/verify-windows-release-v2.py) 核对确切条款和安装器字节，用 [CUDA 输入预检](apps/node/qa/windows-prerelease/cuda_build_input_preflight.py) 检查官方依赖和许可证据的绑定；两者都不验证签名或授予分发权。

[Windows CUDA 多用户未签名测试方案](apps/node/README.windows-cuda-unsigned-test.md) 在普通注册用户登录、逐账号确认条款和未签名风险后提供站内下载，无需逐账授权。此候选目前未开放；正式签名通道不变。系统或组织策略阻止时停止，不关闭安全防护。

公网闭环仅在相关能力分别获批并实际开放后验收：登录原账号 → 在模型服务页亲自保存 HopsAPI Key、请求模型列表、选择模型并按约定发起一次真实推理 → 从站内下载并安装获批的 Windows CUDA 包，再由同一账号批准设备绑定，确认 RTX 3070 Ti 和在线状态 → LiveTalking 选择该模型与本机，生成台词并确认播报，验证网页端实时画面和声音，再中断、停止并启动新会话。检查另一账号不能选用此模型或节点、撤销设备后不能接单。Key 不进入设备、聊天或 Git；不使用云 GPU、平台 Key 或模拟回退。

## 正式算力架构（目标，尚未上线）

应用商店的 GPU 应用默认只调度用户自己绑定的节点，不租用云端 GPU。Windows/Linux 节点通过浏览器登录并授权，随后用独立设备凭证主动连接站点。以 LiveTalking 为首个应用：网页发起和控制会话，节点执行 CUDA 渲染并回传媒体；服务器管理账号、应用目录、调度、受控 API 和必要的媒体转发，不执行渲染。

找不到本账号可用的兼容节点时，提示安装、绑定或恢复节点；不自动转向其他账号、云算力、CPU 或演示。独立的浏览器免费演示不会派单。节点协议不依赖桌面界面或设备形态，后续硬件盒子沿用相同授权、能力登记和会话协议。

[自有算力联合验收](ARCHITECTURE.md#自有算力联合验收) · [当前交付状态](PROGRESS.md)。

## 旧本地原型的验证范围

商店、客户实例、任务、模拟账本与站内工作台可在本地联调。停止任务保留配置。默认使用单机状态文件，可选 PostgreSQL 仅保存原型状态。

## 其他平台扩展方向

更广泛的账号身份验证、应用审核及更多类型的节点应用可以单独演进。现有非现金积分不等同于真实支付；自有设备的 GPU 执行不会产生平台租赁费用。

## 旧原型开发环境（仅限旧版）

目录里的文案和数字人分别用于观察表单提交与持续交互，不代表商店的品类范围。演示时可先用“给一款户外水杯写商品介绍”查看推荐与预填，再对比下列控制台操作。完成后切换商户，核对另一账户是否能看到刚才的实例和账单。仓库接入可用 `https://github.com/assafelovic/gpt-researcher` 测试公开元数据初筛。


Windows 需要 Node.js 22、Go 和 Python 3.9+。在仓库根目录打开 PowerShell：

```powershell
Copy-Item .env.example .env  # 可选，默认不连接外部服务
.\scripts\dev.ps1
```

打开 http://localhost:3000 。使用 `merchant-a` / `merchant-a-demo` 登录；切换到 `merchant-b` / `merchant-b-demo` 可验证商户乙不会看到商户甲的实例与历史。固定账号与演示钱包仅用于旧版本地原型，2.0 邮箱模式禁用这些账号，不应将演示环境开放到公网。

1. 从应用商店打开 **数字人直播工作台**，创建直播间并保存商品与话术。
2. 在独立控制台内点击播报，查看原创建模动画、字幕和浏览器语音；也可打断。试播不创建账单。可用语音取决于浏览器和系统。
3. 选演示模式，确认权限和本场预算后启动，观察运行费用；点击平台的 **紧急停止**，然后打开任务和账单查看记录。
4. **商品文案** 提供可直接使用的文案；本地原型使用模板，不会调用付费模型（设置模型变量也不会开启公开平台的 K1KN 调用）。管家只推荐和预填，不会启动任务。开发者接入只查 GitHub 元数据并生成配置草案，不执行外部代码，也不会自动发布。

也可使用开发用 Compose：在 `.env` 中填入仅用于开发的高随机度 `RUNTIME_SECRET`，执行 `docker compose --env-file .env -f deploy/compose.yaml up`。Compose 只将 Web 和 Studio 发布到本机环回地址；数据库账本和正式部署拓扑不是此 Compose 的目标。

## 服务器内部试用（不对公网）

私有预览使用独立的 PostgreSQL、API、Worker、Gateway、助手和 Studio 运行组件。管理员通过 SSH 隧道授权访问；这里的本地演示账号不能用于服务器。离线预览不使用付费模型或真实支付。旧私有 HopsAPI 配置不作为正式个人模型链路或其回退。预览的访问、打包、运维和边界由管理员从受保护的内部运维工作树获取；仅公开源码的检出不包含生产配置或审批材料。

## 历史私有预览：上游 LiveTalking 适配

旧 WebRTC 适配和原型积分说明未随离线源码提供。[旧试用契约](contracts/livetalking-trial.md)仅供历史参考，不作为应用商店的自有节点启动方式或回退方案。现行设计见 [系统架构](ARCHITECTURE.md)。

## 目录与验证

| 目录 | 用途 |
|---|---|
| `apps/web` | Next.js 应用商店、直播工作台、任务、账单、开发者接入 |
| `apps/studio` | 独立源直播控制台、LiveTalking 适配 |
| `apps/node` | Windows/Linux 节点客户端、设备授权与本机应用执行 |
| `services/core` | Go 控制面，负责租户、实例、预算和任务生命周期 |
| `services/agents` | FastAPI 管家、接入分析、话术生成 |
| `contracts` | OpenAPI、服务端与 iframe 桥接约定 |
| `agents/livetalking` | 内置应用的集成预览清单，不是已签名发布包 |

在各模块目录单独运行检查：Core 与 Node `go test ./...`、`go vet ./...`；Studio `npm test`；Web `npm ci` 后运行 `npm test`、`npm run typecheck`、`npm run build`；助手安装测试依赖后运行 `python -m pytest`。上述开发检查不能替代真实数据库、节点或 GPU 验收。

[节点模块](apps/node/README.md)中的现有运行说明以其标注版本为准；CPU 节点不是正式 GPU 客户端。节点 0.2 的安装、驱动兼容性和下载校验以通过验收后的发布说明为准。


## 模块说明

[主站](apps/web/README.md) · [数字人控制台](apps/studio/README.md) · [核心服务](services/core/README.md) · [辅助服务](services/agents/README.md) · [原型接口](contracts/integration.md)

共享代码时排除实际环境变量文件、本地状态、缓存与依赖目录。不得将演示账号或未签名镜像用于生产。
