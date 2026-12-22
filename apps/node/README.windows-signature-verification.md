# DeepAI Windows 签名核验（不签名、不发证、不付款）

**DeepAI** 是本次拟用发布品牌，`deepaifund@gmail.com` 是用户给出的联系邮箱。二者不是被受信 CA 验证的签名主体，也不证明品牌使用权。向公众发布前需审核品牌/商标、证书会显示的实际经核验姓名、版权和条款；不让个人把自己声称为未获核验的组织。签名证明的是文件完整性和证书所担保的身份，不是商标授权、适用法律许可、Windows Defender/SmartScreen 保证或生产发布批准。

## 在美国或中国大陆作为个人时

- 若本人确实符合微软核实的美国或加拿大个人条件，可核对 [Microsoft Artifact Signing 概述](https://learn.microsoft.com/en-us/azure/artifact-signing/overview) 和[设置说明](https://learn.microsoft.com/en-us/azure/artifact-signing/quickstart)。微软的 **Public Trust 个人签名**按验证的地域、个人账单和政府证件一致性办理；联系邮箱或打算在美国分发不能替代本人资格。本文不创建 Azure 账号、提交身份、付款或接受条款。
- 若实际个人主体在中国大陆，微软当前 Public Trust 个人地域规则不能据此满足。使用商业证书前咨询受信 CA 是否**明确**接受该地区的自然人、向目标 Windows 信任链签发代码签名证书、允许所需硬件/签名服务，并确认中美交付范围及合规。不要使用借用的组织、伪造地域、导出的私钥或临时自签来冒充公开受信发行。Windows 本地信任、Microsoft Store 发布、企业私有证书属于不同流程，不等于可供普通用户公网下载的受信 EXE。
- 依据 [CA/Browser Forum Code Signing Requirements](https://cabforum.org/working-groups/code-signing/requirements/)，受信代码签名私钥应由合格硬件或受审签名服务管理。签署由明确授权的身份所有者完成，代理不查看/列出个人证书库、不操作令牌、不得导出私钥或把凭据交给代码/CI。审批要求和适用法律另外核对，本文件不是法律意见。

## 可审计、只读的核验流程

1. 确认准确源码、包内容、条款和版本；记录内层 CPU GUI 的精确字节和纯本地验证。不要先签含合成条款的候选。确认签名主体、该主体的公有 DER 证书 SHA-256、签署权限及时间戳服务，由所有者单独审批。
2. 使用只读脚本核对每个待签 EXE 的独立大小/SHA、Windows x64 GUI PE 和确实未签名状态。签内层 GUI 后先核验；用**已签且另行复核 SHA 的内层**重新装配外层安装器，再核验与签外层。所有者用受审 SDK、非导出硬件/服务和 SHA-256 文件摘要、RFC 3161 SHA-256 时间戳。此处不提供一个会实际签名的脚本，不允许静默选择任一当前凭据或把任何私钥传给助手。
3. 记录签后外层、内层的大小/SHA（与签前不同）与具体公有证书。对精确 signed EXE 使用 Windows Authenticode 和独立信任确认的 SDK SignTool `verify /pa /all /tw`。只允许 valid **嵌入**签名和有效时间戳，不接受目录签名作为发布 EXE 的替代，不关闭信任/吊销检查。证书链或时间戳验证可能需要所有者批准的 PKI 网络; 在隔离网络不可达时就留未验证，不加绕过开关。
4. 由另一普通 Windows 环境复核证书和受信链；走正常下载/Explorer 策略核对发布者、来源标记和提示，不替用户点击。最终只将已签外层 SHA/大小和完全一致的条款交给独立发布批准者；签名不会替代 Windows 发布门禁。

脚本 [verify-windows-base-signature.ps1](verify-windows-base-signature.ps1) 只读本机提供的确切文件，不运行目标、无身份签署或私钥动作；不输出证书主体、无关证书或账号信息。

```powershell
# 将占位内容替换为独立批准记录，分别对内层/外层执行。
.\verify-windows-base-signature.ps1 -Phase PreSign -Exe '<待签绝对路径>' `
  -ExpectedSha256 '<签前哈希>' -ExpectedBytes <签前字节数>

.\verify-windows-base-signature.ps1 -Phase PostSign -Exe '<签后绝对路径>' `
  -ExpectedSha256 '<签后哈希>' -ExpectedBytes <签后字节数> `
  -ExpectedSignerCertSha256 '<核验的签名公有证书 DER SHA-256>' `
  -SignTool '<独立核验的 SDK signtool.exe>' -SignToolSha256 '<SDK 工具哈希>'
```

参考：[Microsoft SignTool](https://learn.microsoft.com/en-us/windows/win32/seccrypto/signtool) · [Get-AuthenticodeSignature](https://learn.microsoft.com/en-us/powershell/module/microsoft.powershell.security/get-authenticodesignature)。

本机只读查找到 `Get-AuthenticodeSignature`；未发现可用 Windows SDK `signtool.exe`（PATH/标准 SDK x64 目录）。对确切内部未签名候选已实际验证签前成功、错误哈希拒绝、签后阶段检测 `NotSigned` 并拒绝，原候选字节不变。**没有真正签署的 DeepAI EXE、签名者或 SDK，因而没有正向签后验证。** 不索要账号、证书私钥或身份证件给助手。
