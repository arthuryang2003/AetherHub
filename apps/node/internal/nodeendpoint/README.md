# 节点固定 HTTPS 入口

| 构建 | `Origin` | 节点 TLS 信任 |
| --- | --- | --- |
| 默认 Go 构建，当前仅内测 | `https://deepaichain.net` | 系统标准信任和域名校验 |
| 上海临时 IP 测试构建，`aetherhub_node_ip_test` | `https://43.142.18.248` | 系统标准信任和证书 IP SAN 校验，独立凭据与历史目录 |
| 独立本地联调构建，`aetherhub_node_local_endpoint` | `https://127.0.0.2:56443` | 仅本次编译带入的一张隔离实例公开根 CA，核对 IP SAN |
| 独立模型联测，`aetherhub_node_local_endpoint,aetherhub_node_model_fixture` | `https://127.0.0.3:57643` | 仅模型联测实例的单张公开根 CA，核对 IP SAN |

`VerificationURI` 始终是当前 `Origin` 加 `/?node=pair`。主包接线时，在 `client.go` 将 `origin`、`verificationURI` 和 `wireLimit` 分别指向 `nodeendpoint.Origin`、`nodeendpoint.VerificationURI` 和 `nodeendpoint.NodeWireLimit`。用 `nodeendpoint.NewClient()` 构造 `apiClient.http`，构造失败时终止当前命令或界面动作。普通请求继续由 `apiClient.send` 核对方法、操作路径、凭据、租约和 72 KiB 响应限制。`NewClient` 提供 8 秒超时、普通请求体限制、固定 HTTPS 主机和端口、精确 Origin 及防止重放的传输。`guiApprovalURL` 同样指向 `nodeendpoint.VerificationURI`，保留配对回执与 GUI 打开地址的精确校验。

`chatbridge.NewHTTPTransport` 使用专用 `NewChatClient`。两种客户端都采用 TLS 1.2 或更高版本、HTTP/1.1、直接连接、禁用自动重定向、Cookie、压缩与连接复用。编译确定目标，调用接口没有 URL、信任库或 TLS 跳过选项。默认客户端拒绝 `SSL_CERT_FILE` 和 `SSL_CERT_DIR` 证书覆盖。

## 单独编译本地联调客户端

在主包接线后，从 `apps/node` 用已准备好的离线 Go 和独立缓存执行以下 PowerShell 命令。`$isolatedPublicRoot` 是获准联调实例提供的公开 `root.crt` 绝对路径。它应只含一个 PEM 根证书。使用实例交接时核对过的根证书，省略私钥、服务器证书链、Cookie、设备令牌和其他运行数据。`$localOutput` 指向独立、已忽略的联调输出目录下的本地专用 EXE 路径。

```powershell
$env:GOFLAGS = ''
$publicRoot64 = [Convert]::ToBase64String([IO.File]::ReadAllBytes($isolatedPublicRoot))
go build -buildvcs=false -tags aetherhub_node_local_endpoint `
  -ldflags "-X aetherhub/node/internal/nodeendpoint.localRootPEMBase64=$publicRoot64" `
  -o $localOutput .
```

本地客户端构造时检查证书格式、自签名 CA 和有效期。缺失、解析失败或不合格时，普通及聊天客户端构造均失败关闭。证书更换后重新构建本地客户端。默认构建只使用系统信任。现有 CUDA release 和安装器 bundle 标签与本地入口标签组合时编译失败。本地专用 EXE 使用独立输出，留在隔离联调目录，发布流水线继续走原有门禁。浏览器配对使用浏览器自己的证书校验，应用内根证书只供 Go 客户端使用。

原生测试使用动态分配的独立 loopback 端口，覆盖 TLS、路由和失败行为。测试构造时检查固定本地 profile 的地址和信任配置。真实 `127.0.0.2:56443` 实例的验证由后续联调完成。


## 独立模型联测构建

从 `apps/node` 构建。`$modelFixturePublicRoot` 由本次模型联测实例提供，只指向公开根证书。CLI 版支持手动使用 `pair --name "Model fixture"`、`run --storage-only`。构建时根证书使用专用链接符号。

```powershell
$goExe = (Resolve-Path '../../services/core/.aether/toolchain/golang.org/toolchain@v0.0.1-go1.24.11.windows-amd64/bin/go.exe').Path
$modelFixturePublicRoot = 'D:\fixture\model-instance\root.crt'
$isolatedOutput = (New-Item -ItemType Directory -Force '.aether/model-fixture-node').FullName
$rootBase64 = [Convert]::ToBase64String([IO.File]::ReadAllBytes($modelFixturePublicRoot))
$env:GOFLAGS = ''
$env:GOTOOLCHAIN = 'local'
$env:GOPROXY = 'off'
$env:GOSUMDB = 'off'
$env:GOWORK = 'off'
$env:GOENV = 'off'
$env:CGO_ENABLED = '0'
$env:GOOS = 'windows'
$env:GOARCH = 'amd64'
$env:GOCACHE = (New-Item -ItemType Directory -Force (Join-Path $isolatedOutput 'cache')).FullName
$env:GOPATH = (New-Item -ItemType Directory -Force (Join-Path $isolatedOutput 'gopath')).FullName
$env:GOMODCACHE = (New-Item -ItemType Directory -Force (Join-Path $isolatedOutput 'mod')).FullName
$env:GOTMPDIR = (New-Item -ItemType Directory -Force (Join-Path $isolatedOutput 'tmp')).FullName
$env:TMP = $env:GOTMPDIR
$env:TEMP = $env:GOTMPDIR
$env:TEST_TELEMETRY_DIR = (New-Item -ItemType Directory -Force (Join-Path $isolatedOutput 'telemetry')).FullName
& $goExe build -trimpath -buildvcs=false '-tags=aetherhub_node_local_endpoint,aetherhub_node_model_fixture' `
  -ldflags "-X aetherhub/node/internal/nodeendpoint.modelFixtureRootPEMBase64=$rootBase64" `
  -o (Join-Path $isolatedOutput 'DO-NOT-DISTRIBUTE-model-fixture-node.exe') .
```

基础 GUI 外壳可在相同命令的标签列表追加 `aetherhub_node_gui`，在 `-ldflags` 加 `-H windowsgui`，使用独立输出名称。原有 GUI 的开关接线由桌面界面消费宿主接口。模型联测 CLI 可用 `run --storage-only` 直接走主包路径。

配对页固定为 `https://127.0.0.3:57643/?node=pair`。凭据、运行锁及聊天目录追加 `ModelFixture-<CA DER SHA-256 的前 128 位>`。独立 CA 会得到不同的数据目录。发布和安装器 bundle 标签与该 profile 不可组合。既有默认入口、.2 入口及其数据目录继续使用原构建配置。
