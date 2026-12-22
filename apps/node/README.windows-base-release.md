# Windows x64 基础版发布工序（仅供审查）

基础安装器是单个外层图形 EXE，内部只有第一方 CPU GUI、`windows-terms.txt` 的原始 UTF-8 和一份逐项绑定摘要的 `base` 描述。**本工序不授权发布、不签名，也不安装第三方依赖。** 不使用旧 ZIP 或内部 CUDA 验收包作为基础版。

## 精确摘要与批准

拟发布显示名 **DeepAI**（个人发布，初始面向美国和中国），支持与隐私联系人 **deepaifund@gmail.com**。显示名不是证书主体，不表示公司登记或第三方关联。使用[条款草稿](../../docs/windows-node-terms.draft.zh-en.md)与[隐私草稿](../../docs/windows-node-privacy.draft.zh-en.md)审查最终实际主体、数据处理与适用条款。审核基础包的 Go 工具链和实际编入组件，原样保留适用的 [Go LICENSE](../../services/worker/gpu/livetalking/release-notices/GO-LICENSE.txt) 与 [Go PATENTS](../../services/worker/gpu/livetalking/release-notices/GO-PATENTS.txt)及其他准确通知；这些参考文件不是所有组件均获授权的证明。基础包不含 CUDA 或语音。

1. 按 [基础运行时说明](README.windows-base.md) 将 tagged GUI 构建到新的隔离目录，审核源清单，并取得内层 GUI EXE 的独立批准大小和 SHA-256。记录 Go 版本、编译参数、测试和实际 PE 子系统；通用离线 CLI 不是基础 GUI。
2. 审核负责人提供 `windows-terms.txt` 的**确切 UTF-8 字节**，最大 32768 B、无 BOM，不从网页格式转换或重生成。条款必须描述：发布者和联系渠道；基础版支持范围及当前站点 pairing/CPU 开关真实状态；Web 下载同意和**另行本地安装同意**；升级/回滚、确切自启清理和卸载保留本机凭据/服务端记录；默认不自启/不工作、不发送资源遥测。未审查以明示“不得发布”的合成条款做隔离验收，不能当正式条款。
3. 在普通 PowerShell 中执行下面的构建。安装器把输入内容复制到新审查目录、复核 SHA，以 tagged Go 构建外层 GUI。输出仅标记 `unsigned_owner_review_only`，不会写公开下载清单。只接受 `profile=base`，没有目录或 URL 型依赖。

```powershell
.\pack-windows-base.ps1 -Go '<审核的 go.exe>' `
  -NodeExe '<已审核的 AetherHubNode.exe>' -NodeSha256 '<内层 SHA-256>' `
  -TermsFile '<确切的 windows-terms.txt>' -TermsSha256 '<条款 SHA-256>' `
  -Version '0.2.1' -TermsVersion '<经审核的条款版号>' -OutDir '<未存在的隔离输出目录>'
```

4. 审核 `SETUP-SOURCE.SHA256`、`BASE-SETUP-RECORD.json`、外层 EXE 和外部条款副本。外层 EXE 的大小和哈希与内层不同；任何签名/重新构建会使外层字节改变，必须更新摘要、复验，并重新制作审批记录。原生执行尊重 Windows 标记和政策，安装复制内层时保留外层的下载来源分类；不会要求关闭、绕过或代点系统安全提示。
5. 发布系统仅收到最终受审、签名后**外层** `aether-node-windows-amd64.exe` 大小与 SHA-256、`profile=base`、三段纯数字 release version、条款版号、完全相同的 `windows-terms.txt` 大小/SHA-256，以及独立内层/源清单作旁证。在管理员独立审核前不生成公开批准清单、不挂下载目录。下载与 Node pairing、GPU、BYOK、第三方网络许可彼此独立。

## 本地操作

- 上手先看外层图形窗口，安装/升级/回滚每次要确认当前嵌入版本与条款，拒绝/取消不会创建安装目录。回滚用**上一版受审完整安装器**，按其对应条款重新确认；不会自动下载旧版。
- 安装到当前 Windows 用户的 `%LOCALAPPDATA%\AetherHub\NodeBaseApp\AetherHubNode.exe`；从固定本机 ACL/named-stream 文件系统安装，拒绝不可信路径和无主标识的目标。更新只替换确切自有文件，活动 GUI、Windows 拒绝重命名或校验失败时旧程序保留。证据与来源分类随二进制原子生效。Windows 系统掉电、外部程序篡改或强杀不承诺跨系统事务。
- “登录时打开”有独立确认；只管理本产品自有的单个当前用户启动项，既不创建服务、也不执行任务。Windows 自己的允许/禁止策略仍有效。托盘也是空闲时单次自选。卸载明确保留配对凭据和服务器数据；有确切自身启动项时先删除该项，如果文件随后无法移除，则如实显示“启动项已关闭，程序尚未移除”。

## 隔离验收

- 普通用户 Windows amd64，无 Python、CUDA、GPU、音色、包管理器或付费账户。用 `SETUP_BASE_TEST_REAL_GUI=<exact inner EXE>` 执行 `go test -count=1 -tags aetherhub_setup_gui ./cmd/setup-base` 和对应 `go vet`。启动项逻辑注入内存替身，真实 Windows 文件行为在临时干净目录内测试；这**不是**登录真实桌面用户的验证。
- 对外层的合成条款包，测试可用同一隔离 `review-source` 运行 `go test -count=1 -tags aetherhub_setup_gui,aetherhub_setup_bundle ./cmd/setup-base`；记录 exact payload/terms/source/package 四类摘要。超过权限需另授权在独立干净 Windows fixture 用户中实际核验明确启用/禁用启动项、托盘、拒绝/确认前后，以及真正的普通用户界面交互，再清理；不得修改当前真实用户的启动设置或登录状态。
- 验收不运行 GPU、外部供应商或真实配对；Core 的批准、下载授权和现场发布由其他独立审查执行。

## GPU / 可选依赖隔离

此前的 [私有 GPU 套件](README.windows-maintained.md) 只能维持已审核内部状态：它先展示固定版本、供应商 URL、字节数及 SHA-256，只有明确接受后才允许获取 CPython / 四个 wheel；同样支持离线审核资产、原子验证和失败保留、不下载驱动或语音。不能将下载同意解释为发布许可。

CUDA 11.7 静态 redistributables、Microsoft 编译/CRT 系列和 Windows System.Speech 中文 Huihui 的普遍公网语音转发条款尚无统一批准。公开基础包不包含该套件或依赖；可替代的中文语音方案也要分别核查引擎、权重/音色及来源。待权利人/发布者确认准确库、架构、分发地区/用途、下游条件、voice/权利链并复验**新包**之前，不向用户提供新 GPU 下载或默认选择，不替用户接受条款。
