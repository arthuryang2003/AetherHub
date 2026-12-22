# AetherHub Node — Windows x64 CUDA 内部图形测试版

**NOT APPROVED FOR PUBLICATION / 禁止公开分发。** 这是独立的内部测试包，不是 Windows CPU 基础版，不进入公开下载目录。未签名候选包不可用来证明发行者身份。只有测试负责人已通过受信渠道核对准确包摘要、明确批准测试和目标环境时才继续；不要绕过 Windows 或浏览器警告。核验由测试负责人完成，应用用户不需读写命令或手填散列。

1. 在自己有权限的固定本地 NTFS 文件夹中完整解压测试包（只有 140 个 UTF-16 字符以内的文件夹路径受支持；不要使用共享、网络或重解析路径）。以普通用户打开 `AetherHubSetup-InternalCUDA.exe`。图形界面展示确切名称、版本、字节数、SHA-256 和官方 HTTPS 链接：CPython、NumPy、OpenCV headless、tqdm、colorama，总计 71,909,745 字节。拒绝/关闭不会下载或安装。只有先选择同意并再点击“下载并安装”才会下载。安装失败不会覆盖既有 `local-media`，也不会自动启动任何程序。
2. 项目不捆绑也不安装 NVIDIA 驱动、.NET、VC++ v14 x64/UCRT 或中文 Windows 语音。需已有兼容的 NVIDIA **sm_86** 与本机 **zh-CN SAPI** 语音等准备条件。安装只验证下载内容与隔离 Python / 图像依赖；不等于 CUDA 或语音可用。该包不授予第三方安装、转分发或向浏览器转发语音的权利。语音转发和公开分发权限另行审查。
3. 在相同文件夹手动打开 `AetherHubNode-InternalCUDA.exe`，点击“本机 CUDA 检查”。程序固定校验相邻 `local-media` 的全部文件，再运行有时限的实际 CUDA / 本机语音检查，等待自有进程释放。此步骤不连接服务端。没有通过时不能启动；不降级为 CPU，也不尝试其他服务。
4. 仅在指定隔离环境和批准的测试账号内，手动开始设备配对并按界面打开 HTTPS 批准页，核对设备名和临时代码。本包不更改主机或浏览器路由，不提供环境变量、命令行或代理覆盖；批准页未在准备好的隔离环境可用则停止。GUI 将 CUDA 设备的 Windows 凭据与基础版分开；本机清除 CUDA 凭据不会清除 CPU 基础版，也不会撤销服务端设备或自动发起新配对。应在“我的节点”先撤销不再使用的旧节点。请勿分享授权代码。
5. 配对不启动工作器。按需单击“启动 GPU 工作者”，应用重新验证固定依赖并执行本机检查，随后才可声明 LiveTalking CUDA 能力；只有服务器在线回执才展示已在线。它只承接已授权的 LiveTalking 会话，不承接 CPU 任务、不发送 CPU/RAM 遥测。手动启动工作器也不意味着创建了会话；仍须在 Web 应用中选择节点并批准。点“停止工作者”后确认本机和网页状态；未获回执不等同远端暂停。退出授权是独立操作。通知区域仅允许空闲，无开机自启动、服务或任何隐藏工作。

操作前须由负责人取得针对**当前精确字节**的隔离 Windows 端到端授权。旧内部 CLI 包的硬件测试不能转移到本 GUI 包。当前包不能用于生产、公开下载安装或费用计量测试。

## Reviewer build (not an end-user flow)

The existing `cmd/release` builder adds `-windows-internal-cuda-gui-seed` with the reviewed maintained seed and an empty absolute private output directory. The GUI builder uses separate profile tags and ZIP/metadata names; both binaries are checked as AMD64 GUI PE images. It embeds the maintained media seed pin in setup, retains fixed third-party notices, and emits an internal package inventory. No wheels, language packs, drivers, signing certificate, activation commands, public terms, or public manifest are included. Nothing is uploaded or installed by the builder.
