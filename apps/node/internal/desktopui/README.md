# AetherHub Desktop · 等待授权

Windows x64 原生单屏样稿。Go 通过系统 Win32、GDI 和 GDI+ 创建真实窗口。基准尺寸为 420 × 600 DIP，标题栏 44 DIP，配对码使用 36 DIP 等宽字体。工作区较矮时先收紧间距，再让中部滚动，底部操作始终留在窗口内。

样稿使用合成设备名和演示短码。样稿按钮通过本地回调演示等待、取消和重新获取。没有网络、浏览器、剪贴板或账号操作。

## 运行与复验

在 `apps/node/internal/desktopui` 中运行。以仓库现有 Windows Go 1.24.11 为例。

```powershell
$goExe = (Resolve-Path '..\..\..\..\services\core\.aether\toolchain\golang.org\toolchain@v0.0.1-go1.24.11.windows-amd64\bin\go.exe').Path
& .\verify.ps1 -Go $goExe
& .\.aether\preview.exe -state waiting
```

也可把 `-Go` 指向其它已有且满足 `apps/node/go.mod` 版本要求的 Windows Go 工具链。预览入口支持 `waiting`、`urgent`、`expired`、`error`、`unconfirmed` 和 `cancelling`。Tab / Shift+Tab 切换焦点，Enter 激活焦点按钮，Esc 执行取消或返回。较短窗口可用滚轮、Page Up / Page Down 和 Home / End 查看中部内容。

`verify.ps1` 在 `CGO_ENABLED=0`、本地工具链和禁用 Go 下载的配置下运行 `go test`、`go vet` 和独立入口的 `go build`。UI Automation 步骤启动并关闭自己创建的样稿窗口。无交互桌面时可加 `-SkipUIAutomation` 保留 HWND 与离屏绘制检查。

验证日志和 PNG 在 `.aether/evidence/`。PNG 是测试向本程序 HWND 发送 `WM_PRINTCLIENT` 得到的 Win32 客户区绘制结果。捕获复用窗口和子控件的原生绘制，以及当前 HWND 的焦点、禁用和滚动状态。

| 证据 | 验证方式 |
| --- | --- |
| `native-current-dpi.png` | 当前 Windows 显示器的 HWND、DPI、工作区及字体 |
| `injected-{100,125,150,200}-percent.png` | 真实 HWND 收到各档测试注入的 `WM_DPICHANGED`，核对建议矩形、重排及字体变化 |
| `injected-150-small-work-area.png` | 1366 × 768 屏幕预留 72 像素任务栏后，1366 × 696 工作区的测试条件 |
| `injected-150-narrow-*.png` | 435 像素宽的完整视图，以及较矮窗口的滚动前后视图 |
| `injected-100-*.png` | 最后 60 秒、过期、网络错误、无法确认、取消中和注入高对比度 |
| `verify.log` | 构建、Go 测试和独立进程的 UI Automation 记录 |

当前显示器 DPI、注入缩放和跨物理显示器拖动是三种独立验证。注入高对比度只验证系统色绘制分支。本轮没有调整显示器或 Windows 对比度设置。

## 接入节点

节点在 `pairWithCode` 完成现有响应校验后，用 `desktopui.Pairing` 传入设备名、`UserCode` 和 `ExpiresAt`。当前 `/api/node/device/start` 只提供 `expires_at`。视图按契约的 5 分钟时长从到期点回推 `IssuedAt`，并允许节点传入轮询使用的 `LocalDeadline`（现有实现为 `min(ExpiresAt, requestStarted + 5 分钟)`）。获准的未来契约若返回服务端起点，可以直接填写 `IssuedAt`。

在专用 UI 线程的入口调用 `desktopui.Run(ctx, Options{Initial, Updates, OnAction})`。通过 `Updates` 按顺序发送状态快照，操作成功、回到上一屏或退出时取消上下文。回调在 UI 线程运行，因此应立即把动作交给节点状态所有者，由它串行处理动作和轮询结果。取消和重试进行中请保留操作状态，避免旧轮询结果重新启用按钮。

| 动作 | 节点负责 |
| --- | --- |
| `CopyAndOpen` | 再次核对短码及截止时间，沿用批准的网址政策，复制短码后打开固定网页 |
| `Cancel` | 停止或确认当前配对流，按现有策略报告结果 |
| `RequestNew` | 明确请求新的设备码，并发送新的已校验快照 |
| `Retry` | 重试原失败操作；只有已确认重试安全时才设置 `CanRetry` |
| `Back` | 退出当前单屏，返回配对入口 |

现有 GUI 回调目前只接收短码。后续接入时，节点主包需同时传递已校验的到期时间和本地截止时间。设备密钥、节点令牌及服务端返回的跳转地址不进入视图。标题栏当前关闭本单屏，正式客户端的托盘生命周期由节点主程序接管。
