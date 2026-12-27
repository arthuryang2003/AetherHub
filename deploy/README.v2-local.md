# AetherHub 2.0 Windows 隔离联调

从 AetherHub 仓库根目录执行。第一次运行按[Windows 离线启动](../README.md#windows-离线启动)分窗口操作。启动器使用本检出的 Windows PostgreSQL、Mailpit、Caddy、Go 和 Agents 虚拟环境。Go 以已有模块下载缓存为只读离线代理。各环境的后端构建输出、数据库、邮箱与证书位于 `deploy/.aether/` 下。

## 离线启动前

在独立 Windows 标准测试用户或隔离 VM 中使用可写的独立检出。仅使用合成数据和回环网络。主电脑历史使用当前用户的 DPAPI 和系统已知文件夹，工作树隔离不能替代用户隔离。不要共享现有实例的目录、证书、账号或监听端口。

PowerShell 启动器和 [Web 浏览器检查](../apps/web/README.md) 的 `test/browser/v2-real.cjs` 都默认调用 `py -3.10`。如果启动器找不到该版本，在每个运行窗口设置 `AETHER_V2_PYTHON`，值为本机 Python 3.10.x 的绝对可执行文件路径，不能附带参数。两处都在创建运行目录前检查版本，显式指定失败时停止。此设置不替换 Agents 的虚拟环境。

```powershell
# 可选。将示例路径换成本机可信安装路径，或保留默认 py -3.10。
$env:AETHER_V2_PYTHON = 'C:\Tools\Python310\python.exe'
& $env:AETHER_V2_PYTHON -I -B -S -V
& $env:AETHER_V2_PYTHON -B deploy/aetherhub-v2-local.py --help
```

本候选只含源码。启动前按下表核对已获准的离线依赖，勿从其他工作树整目录复制运行状态。

| 组件 | 本地要求 |
| --- | --- |
| PostgreSQL 16、Mailpit、Caddy | 在 `deploy/.aether/` 下提供完整的 `postgres/`（含 `bin/postgres.exe`、`initdb.exe`、`pg_ctl.exe`、`libpq.dll` 及配套文件）、`mailpit/mailpit.exe`、`caddy/caddy.exe`。PG 安装和运行目录须能由 Windows 返回全 ASCII 路径。 |
| Go | 默认使用 `services/core/.aether/toolchain/golang.org/toolchain@v0.0.1-go1.24.11.windows-amd64/bin/go.exe` 及 `services/core/.aether/mod/cache/download`。PowerShell 可用 `-Go`、`-ModuleProxy` 指向独立工具链和只读离线代理目录。 |
| Agents | 普通环境使用 `services/agents/.venv/Scripts/python.exe` 和 [锁定的运行依赖](../services/agents/requirements.txt)，PowerShell 可用 `-AgentsPython` 指定解释器。`infra` 不需要 Go 或 Agents，模型夹具不启动 Agents。 |
| Web | Node.js 22。在全新 `apps/web` 中以完整离线缓存执行 `npm.cmd ci --offline --ignore-scripts --no-audit --no-fund`，使用仓库锁文件。需本地 Chrome 或 Edge，Web 检查可设置 `CHROME_PATH`，联合验收脚本可设置 `AETHER_E2E_CHROME`。 |

`v2-real.cjs` 使用上述默认工具目录，不继承 PowerShell 启动器的命令行选项。免费 CPU 定向测试见 [Web 测试](../apps/web/README.md)，联合验收见 [E2E 说明](../tests/e2e/README.md)。真实外调、发布镜像及运维审批材料均不在离线候选内。

### 在干净检出中装配已核准的依赖

从仓库根目录运行 [装配脚本](prepare-v2-offline.py)。`$source` 指向另一个获准只读的本地分发源，布局须与下方相同。`$npmSource` 是包含 `_cacache` 的实际目录，使用解析后的本地路径。`$python39` 为兼容本批 Agents 二进制的 Windows x64 Python 3.9.12，启动器仍用 Python 3.10.x。Web 使用已安装的 Node.js 22 和 npm 10。只在没有现有 `node_modules`、`.venv` 或运行数据的新检出执行。

下列命令直接调用 Python，装配时即使有 `py` 也要填写解释器路径。按提示输入已有的本地绝对路径，不带引号，不用目录联接或符号链接。

```powershell
$env:AETHER_V2_PYTHON = Read-Host 'Absolute path to Python 3.10 python.exe'
$python39 = Read-Host 'Absolute path to Python 3.9.12 python.exe'
$source = Read-Host 'Approved offline source root containing deploy and services'
$npmSource = Read-Host 'Approved npm cache directory containing _cacache'
$tool = 'deploy/prepare-v2-offline.py'
& $env:AETHER_V2_PYTHON -I -B -S -c 'import sys; sys.exit(sys.version_info[:2] != (3, 10))'
if ($LASTEXITCODE) { throw 'Python 3.10 required' }
$env:TEMP = (New-Item -ItemType Directory -Force deploy/.aether/tmp).FullName
$env:TMP = $env:TEMP
foreach ($part in 'infra', 'go') {
    & $env:AETHER_V2_PYTHON -I -B -S $tool $part $source
    if ($LASTEXITCODE) { throw "Failed to prepare $part" }
}
& $env:AETHER_V2_PYTHON -I -B -S $tool agents $source --python39 $python39
if ($LASTEXITCODE) { throw 'Failed to prepare Agents' }
& $env:AETHER_V2_PYTHON -I -B -S $tool npm $npmSource
if ($LASTEXITCODE) { throw 'Failed to seed npm cache' }
$env:npm_config_cache = (Resolve-Path deploy/.aether/npm).Path
$env:npm_config_offline = 'true'
$env:npm_config_update_notifier = 'false'
$env:NEXT_TELEMETRY_DISABLED = '1'
npm.cmd --prefix apps/web ci --offline --ignore-scripts --no-audit --no-fund
if ($LASTEXITCODE) { throw 'Offline Web installation failed' }
```

- `infra` 从源 `deploy/.aether` 选取 `postgres/postgres-windows-x86_64.txz`、`caddy/caddy.zip`、`mailpit/mailpit.zip`。只解出 PostgreSQL 的程序、库和共享资源及另外两个可执行文件。用 `-Action infra` 验证实际 PG 安装与新运行目录的 ASCII 路径。避免单独运行 Mailpit 的版本查询，它可能检查在线更新。启动器传入 `--disable-version-check`。
- `go` 读取源 `services/core/.aether/toolchain/go.zip` 和 `mod/cache/download` 中 `go.mod` 指定的模块。重算模块压缩包内容和清单的 h1 摘要，比对 `go.sum`。四个程序分发包的 SHA256 固定到本批本地输入，不能替代上游签名验证。
- `agents` 新建无 pip 的虚拟环境，只读取源 `services/agents/.venv/Lib/site-packages` 中 22 个指定分发包的 RECORD 和带摘要的包文件。校验 RECORD 集合、直接依赖版本和文件摘要，排除脚本入口与字节码。HTTPX 使用 certifi 随包的公开根列表，不导入源环境的运行证书、私钥或系统信任设置。
- `npm` 仅按锁文件中 Windows x64 适用项的 SHA512 提取内容到新缓存。工具目录和测试产物不入库。若输入版本不同或目标已有冲突文件，先复核来源，不覆盖现有环境。

## 环境选择

| 环境 | HTTPS | 数据与出站 |
| --- | --- | --- |
| 普通离线 `-Action up` | `https://127.0.0.2:56443` | `v2-parallel-native`，独立 PG、Mailpit、CPU 模板，模型探测、推理、平台计费均关闭。 |
| 独立离线检查 `-Action infra` / `-Action verify` | `https://127.0.0.2:58443` | `v2-offline-check`，PG `58432`、SMTP `58425`、Mailpit `58825`、Core `58880`。每次使用新数据，测试结束自动停止。 |
| 离线模型 `-ModelFixture` | `https://127.0.0.3:57643` | `v2-model-fixture`，PG `57632`、SMTP `57625`、Mailpit `57685`、Core `57680`、Web `57681`。进程内 OpenAI/Gemini/HopsAPI 夹具，真实模型开关关闭，平台扣点只写合成账本。 |

### `.2` 普通离线环境

| 用途 | 地址 |
| --- | --- |
| 浏览器入口与请求 Origin | `https://127.0.0.2:56443` |
| Caddy API 上游 | `127.0.0.1:56880` |
| Caddy Web 上游 | `127.0.0.1:56881` |
| Agents | `127.0.0.1:56882` |
| Mailpit UI | `http://127.0.0.1:56825` |
| 合成邮件 SMTP | `127.0.0.1:56025`，收件地址限定 `@example.test` |
| 合成数据 PostgreSQL | `127.0.0.1:56432`，Core 独立库 `aetherhub_v2` |

```powershell
# 可选的独立检查，依次执行，不启动常驻环境
.\deploy\Start-AetherHubV2Local.ps1 -Action infra
if ($LASTEXITCODE) { throw 'Infrastructure check failed' }
.\deploy\Start-AetherHubV2Local.ps1 -Action verify
if ($LASTEXITCODE) { throw 'Backend check failed' }
```

日常使用按[构建并启动 Web](../README.md#构建并启动-web)、[核实监听并启动普通环境](../README.md#核实监听并启动普通环境)、[邀请登录与免费 CPU 应用](../README.md#邀请登录与免费-cpu-应用)、[停服](../README.md#停服及独立场景)操作。手册中的 `stop` 仅关闭启动器管理的服务，外部 Web 由其启动者单独停止。

`infra` 每次初始化独立 PostgreSQL 和 Mailpit，使用合成 Core/Web 上游测试 Caddy。`verify` 在各自的隔离库测试邀请注册、关闭注册、验证码锁定重启、Cookie、机器接口及免费模板。两项检查共用检查端口，须依次运行。`up` 在前台运行并复用 `local-dev` 数据。新邮箱须持有效邀请码。使用 `-RegistrationClosed` 时仅已有邮箱能收码。旧的 Compose 文件使用独立旧配置及数据目录。

`stop` 向 `local-dev` 的前台启动器发出停止请求，也可以在运行 `up` 的窗口按 `Ctrl+C`。启动器关闭自己启动的 Caddy、Core、Agents、Mailpit 和 PostgreSQL。`infra` 和 `verify` 结束时自动关闭自己的服务。停止时保留数据，回到该环境时重新运行 `up`。启动器发现端口已占用或目标目录存在 `postmaster.pid` 时会停止启动。排查时按监听 PID 和专属运行目录核对归属，旧实例交由其所有者管理。

## 联调

`up` 的 CA 公共证书位于 `deploy/.aether/v2-parallel-native/local-dev/caddy-data/pki/authorities/local/root.crt`。调用方可将这张 CA 用于本轮连接的证书验证。启动器保留系统证书存储设置。

```powershell
$v2ca = 'deploy/.aether/v2-parallel-native/local-dev/caddy-data/pki/authorities/local/root.crt'
curl.exe --ssl-revoke-best-effort --noproxy '*' --cacert $v2ca https://127.0.0.2:56443/api/capabilities
curl.exe --ssl-revoke-best-effort --noproxy '*' --cacert $v2ca https://127.0.0.2:56443/dashboard -o NUL -w '%{http_code}\n'
```

Web 由前端席位启动，监听 `127.0.0.1:56881`，使用 `NEXT_PUBLIC_AUTH_MODE=email-cookie`、`NEXT_PUBLIC_PUBLIC_BEARER=0`、`NEXT_PUBLIC_DISABLE_STUDIO=1` 和 `CORE_URL=http://127.0.0.1:56880`。浏览器通过 `.2` 的 HTTPS 入口访问页面和 API。别用 localhost 或 `.1` 替换浏览器入口。Cookie 按主机隔离，端口由 Core 的精确 Origin 校验区分。联调邮箱使用唯一的 `@example.test` 地址，在 Mailpit UI 查看验证码。

联调管理员邮箱是 `operator@example.test`，由本地 Core 配置。通过邮箱验证码登录后，管理员以当前 Cookie 调用 `POST /api/owner/invites`，请求体为 `{}`。验证码和邀请码仅在测试客户端内存中使用。Core 对同一来源每十分钟允许三次发码，本地整套邮箱探针会用掉这三个名额。Windows 下载目录仅返回内测标识和空列表，本地启动器未配置 Windows 工件或真实模型服务。

Next 的公开变量在构建时固定。离线联调的构建和启动须使用相同认证配置，入口与 Core 地址须对应同一环境。

各 2.0 网关共享 API 路由。Caddy 设置可信来源头，Core 验证机器鉴权和浏览器 Origin。邮箱验证码 4 KiB，节点控制 72 KiB，媒体上传 88 KiB，聊天轮询 128 字节，主电脑绑定 512 字节，浏览器聊天写入 256 KiB，节点聊天回执 2 MiB。推理和个人模型试发 384 KiB，模型登记、授权和定价等写入 8 KiB。NDJSON 流式转发并关闭响应缓存与转换。推理上游等待响应头 110 秒，覆盖 Core 的 95 秒模型阶段及受理结算余量。转发只尝试一次，推理上游每次建立连接。浏览器收到未知结果或断开时沿用原幂等键查询 `GET /api/model-inference/{key}`。当前 Core 的断线回执和 Gemini 思考 Token 预算仍需修复，平台计费维持关闭。

## 联测实例证明

`up` 在真实 Core 返回内测契约、Windows 匿名下载检查通过、TLS 验证成功且确认回环监听归属后，生成 `deploy/.aether/v2-parallel-native/e2e-instance.json`。文件含随机实例 ID、`origin`、`mailpit`、公开 CA 的 `ca_file`、`database`、实际监听及启动器 `pids`、`expires_at`、`isolation` 和 `egress`。礼部尚书先启动 Web 并提供实际监听 PID，工部尚书在启动参数中填写 `-WebPid`。浏览器联验读取证明后校验有效期、监听 PID 和 HTTPS。

```powershell
$v2Proof = 'deploy/.aether/v2-parallel-native/e2e-instance.json'
$v2 = Get-Content -LiteralPath $v2Proof -Raw | ConvertFrom-Json
curl.exe --ssl-revoke-best-effort --noproxy '*' --cacert $v2.ca_file "$($v2.origin)/api/capabilities"
if ($env:AETHER_V2_PYTHON) {
    & $env:AETHER_V2_PYTHON -B deploy/Test-AetherHubV2Local.py --instance $v2Proof
} else {
    py -3.10 -B deploy/Test-AetherHubV2Local.py --instance $v2Proof
}
```

外部 Web 使用已有构建输出启动到 `56881`。最后一条命令只检查本地 Core、Mailpit 与网关，会消耗发码名额，和浏览器验收使用不同实例。证明约每五秒刷新一次，有效期 25 秒。正常退出或发现子进程退出时，启动器先撤下证明再关闭服务。强制终止后以证明有效期和监听 PID 判定有效性。`egress` 描述启动器为其子进程设定的代理、SMTP 和模型开关。主机级网络隔离由独立环境提供。

### `.3` 模型与 Windows 节点联验

工部尚书在仓库根目录执行后端专用验证。它使用新库、合成 Key 和专用 CA，验证 Caddy、Core、PostgreSQL、Mailpit 及合成节点协议，结束后自动关闭。本命令本身会消耗夹具邮箱的发码名额，跨端验收用另一个新实例。

```powershell
.\deploy\Start-AetherHubV2Local.ps1 -Action verify -ModelFixture
```

跨端联跑时，礼部尚书在 `apps/web` 的独立 PowerShell 启动 Web。构建和启动使用同一组变量。

```powershell
$env:NEXT_PUBLIC_AUTH_MODE = 'email-cookie'
$env:NEXT_PUBLIC_PUBLIC_BEARER = '0'
$env:NEXT_PUBLIC_DISABLE_STUDIO = '1'
$env:CORE_URL = 'http://127.0.0.1:57680'
$env:AETHER_WEB_DIST_DIR = '.next-v2-model-fixture'
npm.cmd run build
if ($LASTEXITCODE -ne 0) { throw 'Web build failed' }
npm.cmd run start -- --hostname 127.0.0.1 --port 57681
```

工部尚书在仓库根目录把实际监听 PID 交给启动器，并在前台维持服务。默认最长 30 分钟。

```powershell
$webListenerPid = @(Get-NetTCPConnection -State Listen -LocalAddress 127.0.0.1 -LocalPort 57681).OwningProcess
if (@($webListenerPid).Count -ne 1) { throw 'Expected one Web listener' }
.\deploy\Start-AetherHubV2Local.ps1 -Action up -ModelFixture -WebPid $webListenerPid
```

`READY` 后使用 `deploy/.aether/v2-model-fixture/e2e-instance.json`。`instance` 对应 `deploy/.aether/v2-model-fixture/run-<instance>/`，其中 `core_build.exe` 指向 `local-model-fixture.exe`，`core_sha256` 与 `core_build.sha256` 相同。公开 CA 由 `ca_file` 指向 `caddy-data/pki/authorities/local/root.crt`，`ca_sha256` 为该文件摘要。数据库证明公布 `database.role`、库名、环回地址、端口及 SCRAM 方式。角色来自本次已认证数据库的 `current_user`。生产端核对 PostgreSQL 实例标记、运行中 Core 可执行文件与摘要、监听 PID、公开 CA 和直连/HTTPS 健康标识。证明每约 5 秒重新检查并原子续发，有效期约 25 秒。正常退出撤下证明。消费者还须核对实际 Web 监听 PID 及实例 ID。私有 CA、PG、密钥和运行日志留在 `run-<instance>`，只交接公开 CA 与脱敏证明。

礼部尚书独占浏览器命令，在 `tests/e2e` 执行。Windows 节点构建使用本次 CA，步骤和产物目录 `apps/node/.aether/v2-browser-node/` 见[原生 Windows 宿主](../apps/node/README.windows-host.md#浏览器与原生-cpu-节点交接)。浏览器产物在 `tests/e2e/.local/`，Web 构建在 `apps/web/.next-v2-model-fixture/`。DPAPI 恢复使用同一隔离 Windows 测试用户的系统已知文件夹。

```powershell
$approvedInstance = (Get-Content '../../deploy/.aether/v2-model-fixture/e2e-instance.json' -Raw | ConvertFrom-Json).instance
node path-b-browser.mjs --instance $approvedInstance --node-exe '..\..\apps\node\.aether\v2-browser-node\DO-NOT-DISTRIBUTE-node-v2-model.exe' --scenario full
```

主电脑换机分支还需 `--second-node-exe <第二设备启动路径>`，第二设备须使用独立 Windows 测试资料与系统已知文件夹。单设备命令覆盖同机进程恢复。

工部尚书在仓库根目录停止本轮 `.3` 服务。

```powershell
.\deploy\Start-AetherHubV2Local.ps1 -Action stop -ModelFixture
```

模型样例、未知结果及计费夹具见[本机模型联测](../services/core/LOCAL_MODEL_FIXTURE.md)。本配置的模拟器在 Core 进程内，原生供应商 HTTP 协议另由环回 TLS 用例验证。真实 SES、供应商出站和公网部署另行验收。

### 第四批 `.3` 生产端复核

基线 `1a33f6f` 加第四批在途改动，Windows amd64、Go 1.24.11、PostgreSQL 16.6、Mailpit 1.27.8、Caddy 2.10.2。工部从仓库根目录执行 `-Action verify -ModelFixture`，退出 0。实例 `run-8c7e115b95512815552bd51a44fffd46` 通过专用 HTTPS 和合成节点回执，OpenAI 和 Gemini 各自以个人和平台模式完成三轮，包含个人 24576 字节中文和平台 8 KiB 以上长回复后的追问。平台账户精确余额为 2489、2954 minor，个人余额均维持 3000 minor。

独立生产端探针启动 `aetherhub-v2-local.py up --model-fixture --lifetime-seconds 30`，并执行 `stop --model-fixture`。实例 `run-df62edbb10d3b091a4ce7df9a82cc279` 核实当前 PG 角色、PG 数据目录及监听 PID、Core 和公开 CA 摘要、TLS 实例标识与同实例续发。探针、启动器及停止命令退出 0，证明撤下，专用监听释放。浏览器和 Web 监听的组合验收由礼部负责。

## 既有 `.2` 验证记录

2026-12-26，`1a33f6f` 和当前协作工作区，Windows 原生 PostgreSQL 16.6、Mailpit 1.27.8、Caddy 2.10.2。

| 命令 | 结果与运行目录 |
| --- | --- |
| `Start-AetherHubV2Local.ps1 -Action infra` | 退出 0。`infra-7084ea1873da` 验证 PostgreSQL SCRAM、Mailpit 域名限制、HTTPS、转发头、API/Web 分流、NDJSON 和请求体限制。Web 使用本地回显上游。 |
| `Start-AetherHubV2Local.ps1 -Action verify` | 退出 0。`verify-9d7c54953d4d` 通过真实管理员签发、邀请补填和复用拒绝、20 次并发唯一建号、Cookie、合成设备、模板点数和历史。`verify-closed-7a3290785c2b` 通过关闭注册的统一响应。`verify-lockout-900a59bdacb3` 通过重启后的验证码锁定。 |
| `Start-AetherHubV2Local.ps1 -Action up` 和 `Test-AetherHubV2Local.py --instance` | `local-dev` 正常就绪。外部探针退出 0，实查证明中的监听 PID，确认同一实例续展，以及并行启动被拒绝。 |
| `Start-AetherHubV2Local.ps1 -Action stop` | 停止请求和前台启动器均退出 0。证明已撤下，本轮监听及 PostgreSQL PID 文件已释放，原有 `55432` 监听 PID 保持 `39316`。 |

上述证据覆盖未配置安装包时的匿名目录和下载入口拒绝。实际 Web 构建、获准 Windows 包的下载与安装以及 NVIDIA 实机另待联验。本机工具清单确认 CUDA 11.7 和 MSVC 14.33，`nvidia-smi` 返回权限不足。

## 第三批离线复验

以下命令从 `deploy` 执行，使用 Windows PostgreSQL 16.6、Mailpit 1.27.8、Caddy 2.10.2 和 Go 1.24.11。

| 命令 | 结果 |
| --- | --- |
| `Start-AetherHubV2Local.ps1 -Action infra` | 退出 0，`v2-offline-check/infra-95ee42448623`。SCRAM、Mailpit 限定收件域、HTTPS/NDJSON、定长与分块体积限制均通过。上游收到合成推理后断开浏览器连接，转发计数为 1。 |
| `Start-AetherHubV2Local.ps1 -Action verify` | 退出 0，`verify-6759464c369f`、`verify-closed-c3780adc718b`、`verify-lockout-559d5b32f8b2`。邀请码、20 路并发、会话、锁定重启及模板成功与失败的钱包全量快照核对通过。 |
| `Start-AetherHubV2Local.ps1 -Action verify -ModelFixture` | 退出 0，`v2-model-fixture/run-1b56dc4a221683c2a4ac7789244f7c95`。专用 TLS 标识、四种合成型号、个人零扣费、未知回执、跨账号拒绝、聊天主电脑切换、15 秒轮询和 2 MiB 回执通过。 |
