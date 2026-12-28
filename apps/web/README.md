# AetherHub｜主站前端

主管理员在「设置与账户 → 积分与账单 → 管理员操作 → 管理员管理」输入已注册邮箱并确认授权。移除权限保留账号和余额。受委派的管理员可以签发两类代码和撤销普通受邀账号，无法变更管理员。

邮箱模式下，首页「登录 / 注册」在发码前展示邀请码输入框。管理员在「设置与账户 → 积分与账单 → 管理员操作 → 签发邀请码」获取一次性邀请。新用户填邮箱和邀请码，已有账号只填邮箱。关闭注册时隐藏邀请输入框。按下文构建 `.next-p3-review` 后可运行 `node test/browser/v2-smoke.cjs --invite-entry` 验证移动端输入、无效邀请重试和注册。

## 2.0 P4 助手和主电脑

在 `apps/web` 用 Node.js 22 和已安装的 Chrome 或 Edge 验证。

```powershell
npm.cmd test
npm.cmd run typecheck -- --incremental false
$env:AETHER_P4_RUN = Get-Date -Format yyyyMMdd-HHmmss
node test/browser/p4-build.cjs
node test/browser/p4-smoke.cjs
```

独立构建在 `.next-p4-web-$env:AETHER_P4_RUN/` 复制源码并使用已有本地依赖。截图、报告和浏览器临时目录写入同名前缀加 `-evidence-` 与随机后缀的新目录。脚本只启动 `127.0.0.1:57241` 的合成 Core 和 `127.0.0.1:57242` 的 Web，合成模型和主电脑在夹具内存中运行。Windows 图片来自原生配对界面样稿。实际 Core、主电脑中转、Win32 启停和真实供应商独立验收。

为避免另一浏览器改绑时把旧对话转发给新电脑，Web 只在 Core 声明支持原子主电脑前置条件时开启历史。浏览器夹具以 `X-Chat-Primary-Device: required` 声明并对历史请求按同名请求头的设备 ID 做原子比较。最近对话在侧栏按所选助手读取前五条，从内存传递选中会话和原设备条件，地址栏只显示助手路径。切换设备后，原设备待保存草稿和操作编号留在当前工作区内存，回到原设备才可恢复。浏览器夹具对应本机模型联测文档的 `gpt-fixture`、`gemini-fixture`、`claude-fixture` 和 `general-fixture`。

## 2.0 邮箱内测与下载中心验证

在 `apps/web` 内用 Node.js 22 和本机 Chrome 或 Edge 运行。浏览器脚本只使用环回端口和合成账号、任务、积分与目录。

```powershell
$env:NEXT_PUBLIC_AUTH_MODE = 'email-cookie'
$env:NEXT_PUBLIC_PUBLIC_BEARER = '0'
$env:NEXT_PUBLIC_DISABLE_STUDIO = '1'
$env:NEXT_TELEMETRY_DISABLED = '1'
$env:AETHER_WEB_DIST_DIR = '.next-p3-review'
$env:CORE_URL = 'http://127.0.0.1:56931'
npm.cmd test
npm.cmd run build
npm.cmd run typecheck
node --test test/browser/free-cpu.test.cjs
node test/browser/v2-smoke.cjs --free-cpu
# 另行执行包含视觉、登录及下载流程的完整夹具
node test/browser/v2-smoke.cjs
```

脚本在 `127.0.0.1:56931` 启动 Core 接口夹具，在 `127.0.0.1:56932` 启动独立 Web 构建。四视口、条款、下载、离线任务和历史截图写入 `.next-p3-review-evidence/`。P1/P2 和 P3 首轮证据仍位于 `.next-p12-evidence/` 和 `.next-p3-evidence/`。浏览器检查使用环回 HTTP 安全上下文，拦截通过校验的文件保存动作以核对文件名和字节数。

完成同一份构建后，可运行 `node test/browser/v2-real.cjs` 用真实 Core、Caddy、PostgreSQL、Mailpit 和 Agents 验证。先按 [Windows 离线启动说明](../../deploy/README.v2-local.md) 准备依赖。脚本默认使用 `py -3.10`，也可用 `AETHER_V2_PYTHON` 指定 Python 3.10.x 可执行文件的绝对路径。脚本在 `apps/web/.next-p3-real-*/` 下新建数据和私有 CA，使用独立环回端口，SMTP 只接收 `@example.test`，测试结束关闭进程。用例覆盖邀请码与会话、当前账号的下载资格、120 字边界、CSV 分析、保留行号的原文检索及历史只读回看。脚本先启动 `127.0.0.1:57081` 的 Web，再向隔离启动器声明并核对监听 PID，浏览器从 `https://127.0.0.2:57043` 进入。测试结束先撤回实例证明、关闭后端，再停止 Web。安装包内容、签名配置、Windows 本机安装及 GPU 保留独立实机验收。

免费 CPU 定向夹具和真实依赖用例都检查商品文案 120/121 字符、160 行 CSV、原文第 4 行检索、免费确认和历史只读。通过 CDP 对照浏览器提交和回执，再读取任务详情，检查预算、花费均为零，余额与可用额均为 30 点，无冻结，整数及最小单位流水只含初始发放。定向夹具还注入失败与回执丢失，预期代理输出一次 `ECONNRESET`，只按原幂等键查询，不重复提交。测试不触发模型计费或真实充值。

## 本地原型的验证范围

Next.js、React 和 TypeScript 实现独立商店、详情、免登录样例预览、私有实例、任务、账单、账号及权限控制。应用、会话、费用和任务状态均读取 Core；未上架候选与可运行目录分开显示。仓库分析只生成草案。

## 完整平台架构扩展方向

正式短信及邮箱登录、微信/支付宝/USDC 入金、实名 GPU 试用及设备安装均未开放。工作台顶栏独立展示任务、版本、授权、Core 返回的已耗与预算，并提供紧急停止；打断发言不停止任务。任务快照由 SSE 加载、重连时读取最新 Core 状态，结果可从历史记录打开。

## 从当前目录运行

```powershell
npm.cmd ci
npm.cmd run dev
# 或生产构建
npm.cmd run build
npm.cmd run typecheck
npm.cmd test
npm.cmd start
```

默认 Web `http://localhost:3000`、控制面 `CORE_URL=http://127.0.0.1:8080`、公共工作室 `NEXT_PUBLIC_STUDIO_URL=http://127.0.0.1:3001`。请在构建前提供配置。工作室必须使用不同的主机名，而不只是不同的端口，以隔离宿主会话 Cookie；不要用 `http://127.0.0.1:3000` 打开本地商户页面。

- Next 将同源 `/api/*` 转发至固定控制面，保留 SSE 与浏览器会话。
- 只有公共 Studio 页面可装入 `allow-scripts allow-same-origin` 沙箱。父页校验来源、窗口、通道、活动实时运行 ID 和动作载荷；不向框架发送商户 Cookie、运行密钥或余额信息。
- 浏览器免费预览不创建平台任务。站内模拟/实时任务均须先预览、再授权和选择预算。实时任务还需由配置启用；不会在失败时回退为模拟成功。
- 快捷演示账号仅在 Core `/capabilities` 明确启用演示时显示；内部试用使用管理员发放账号与非现金试用点数，不代表充值、货币换算或真实云账单。
- HopsAPI 与 K1KN 仅在 Core 分别配置时，对商品文案显式开放。确认前可查看所选模型、外部输入授权、7 点成功费和 8 点最低预算；不会默认使用外部模型，也不会在失败时自动重试、切换服务或回退到本地模板。主站不接触密钥。真实 GPU 不可从本地免费演示或 WebRTC 在线状态推断。
- 如果未来的 HTTPS 主站没有独立、受信任的 HTTPS Studio 域名，构建时设置 `NEXT_PUBLIC_DISABLE_STUDIO=1`，同时禁用嵌入和 Studio 新任务入口，并生成 `frame-src 'none'`。即使未设置，HTTPS 公网入口也会在浏览器中拒绝环回、HTTP 和同主机名工作室。SSH 隧道开发仍使用 `localhost`/`127.0.0.1` 双主机名。
- 经授权单独上线公网 IP HTTPS 时，Web 构建及运行都设置 `NEXT_PUBLIC_PUBLIC_BEARER=1`，并须匹配 Core `CORE_AUTH_MODE=public-bearer` 和精确 HTTPS Origin。不同端口不隔离 Cookie，因此该模式仅接收登录 JSON 中的短期令牌，保存在页面内存，经 `Authorization: Bearer` 发送；Fetch SSE 使用相同认证，不把令牌放进 URL 或存储。刷新后重新登录。该模式强制禁用 Studio，并为动态 HTML 设置逐响应 nonce、`connect-src 'self'`、禁止被嵌入和 no-store。HTTPS 边缘须独立清除 Cookie/Set-Cookie、禁止记录会话头及正文、保留 CSP 和 SSE 流。
- 邀请注册仅在公网 HTTPS 服务端能力开启后显示，需管理员的一次性邀请码；注册不返回会话，须另行登录。试用钱包只显示站内非现金点数、冻结与账本，兑换不代表充值或现金，不启用实际支付。
- 「AI 对话」是与应用导购、文案表单分开的通用工作区。会话新建、历史和删除不请求模型；消息由本次显式选择的已开放服务处理，根据服务器的模型资格、共享 UTC 日额度与站内点数判定，完整回复就绪后展示（不做模拟流式）。提交未确认时只查状态，不自动重发或切换模型。支持有限 Markdown 文本和代码复制；HTML、远程图片和链接不会自动渲染或打开。
- 「自有节点」是独立的浏览器下载、设备配对与任务界面。入口 `/?node=pair` 不接收或自动提交短码。匿名只读取经过审查的包清单；只显示同源固定 Windows/Linux 包地址和校验值。真正可用性由控制面授权决定：必须手动核对并批准所属设备，只向选中的在线节点分配固定原创 PNG 或提取式本机 CPU 摘要。不会接受路径、脚本、自由模型命令或网络地址，也不租用云/GPU 或静默重派。
- 公网数字人免费演示使用原创动态示意形象、字幕、可选本机中文语音及本地合成提示音（非语音），可播、打断和再播。不连接 Studio、不上传输入、不使用 GPU。私有隧道保留独立 Studio。
- 「真实限额试用」需要 Core 显式授权，以及用户同意媒体权限后提交 `live-trial`（零商户点数）；默认不开放。工作台由同源 HTTPS Fetch 接收 NDJSON，Canvas 解码 JPEG，WebAudio 播放单声道 PCM；不是 WebRTC，也不采集麦克风、摄像头或公开推流。当前协议仅接本机工作站执行器，不申请云资源。连接只使用一次，不从历史重开，不自动重发命令，不回退到本地模拟；打断和本地关闭都不等于资源释放。停止进度和执行器回执由 Core 查询。
- 「真实 GPU 验收」只接入 Core 的操作员预约、查询和停止接口。页面不会创建供应商资源，预约无费用；未经证实的派发、停止或结果不会显示为 GPU 验收通过。本轮上限为 CUDA 代码执行 30 秒、含冷启动和回收等全部费用 ¥20；不能用内核毫秒数或供应商账单窗口代表完整代码执行时间。真实释放、各阶段时间与最终费用须由授权执行器和控制面核对，费用未落定则等待对账。
