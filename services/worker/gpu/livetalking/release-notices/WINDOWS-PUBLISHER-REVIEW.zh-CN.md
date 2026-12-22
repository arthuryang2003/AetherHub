# Windows Node 发布者审核（内部草案，不构成许可）

**结论：保持 Windows 下载、公开能力和 GPU 入口关闭。** 本表供发布主体及法务确认实际权利、适用地区与条款。内部测试、公开厂商文档、压缩包内声明均不代表授权或同意。账号/Web 发布与此独立。

**计划发布范围（2026-12-22 用户已确认）：** 拟以个人名义发布，首发仅面向美国和中国。该确认记录发布意向，不等于现有构建已满足个人版 Visual Studio 使用条件、适用出口/制裁与分发要求，或 Microsoft 已授权本地语音的浏览器转发。发布前须按实际发布主体、每一目标地区、实际依赖与用途完成审核；任一地区未确认不得在该地区放行，不代用户接受第三方条款。

| 审核项 | 上线前由发布主体确认 |
|---|---|
| NVIDIA CUDA 11.7.0 | 实际静态链接 `cudadevrt.lib`、`cudart_static.lib`（CUDA Runtime 11.7.60），并非零 CUDA 分发。[归档 EULA](https://docs.nvidia.com/cuda/archive/11.7.0/eula/index.html) 的 CUDA Supplement §2.6 Attachment A 列明这两个文件；§§1.1.1–2、1.2、2.1–2.6 的前提仍适用。限实质功能应用内部的指定目标代码；不单独提供 SDK/库、供外部软件调用或再许可，不暗示 NVIDIA 背书。确认下游协议、隐私/安全及用户权利、执行下游条款并在已知或疑似违约时按约通知、出口/制裁/最终用途与地区以及赔偿条款。未使用 SDK 样例；第三方编解码义务按实际内容单独核对。 |
| Microsoft C/C++ | QA 构建用 VS Community 2022 17.3.32804.467 / `cl` 14.33.31629；应按实际链接映射/命令与 [Microsoft Distributable Code 列表](https://learn.microsoft.com/en-us/visualstudio/releases/2022/redistribution) 核对静态 CRT 与实际可分发范围。不随附独立 CRT DLL、SDK、调试运行库或安装器，不等于免审。按实际适用的 [Community 许可](https://visualstudio.microsoft.com/license-terms/vs2022-ga-community/) 核实组织资格、人数与例外（普通非企业场景至多 5 人；企业定义涉及超过 250 台 PC/用户，或年收入达到条款门槛 100 万美元）；不能证实则以合法授权工具链重建并重测。§4 要求外部用户/分销商**同意**至少同等保护可分发代码的条款，并满足实质主要功能等条件。随附版权声明、匿名 ZIP、下载依赖的 `-accept` 均不能代替该同意。 |
| Microsoft 本地语音与转发 | 代码仅在具备许可的本机调用已安装 .NET Framework System.Speech 和精确 `Microsoft Huihui Desktop`，不提供微软语音包、语音程序集、登记项、云合成或录音。机器自带的 Windows Professional OEM/默认英语许可 RTF（2024-04；两个文本为同一 SHA256 `6b5d4b32236a921bacdefe19852ec0699ca2eacd72d4e57f50a2de06ede21c8e`）§2(c)(v) 限制服务器用途、商业托管与网络多人同时使用；§2(d)(iii) 为有限的个人/内部列明功能例外，§2(d)(v) 单列远程访问。需以各分发地区/设备渠道实际 [Windows 条款](https://www.microsoft.com/useterms) 审核当前同一账户、自有电脑合成后经服务短时向浏览器转发的模式。没有找到明确涵盖该模式的语音许可；不要把 API、声音库存、技术可用性、同账户或不保存推定成转发、托管或商业音频许可。明确未获准则关闭该能力或改用经单独核权的方案并重新验收。 |
| Apache / Go / Python 依赖 | LiveTalking pin `6bdf4ddb889e2667508541f2515a756537fc901b` 的根 `LICENSE` 与既有版权保留；该 pin 无额外根 `NOTICE`。`base_avatar.py` 已有显著 AetherHub 改动行；保留日志替换文件的说明。Go 1.27.5 的 `LICENSE`/`PATENTS` 原样随包，复核其他静态依赖。官方单独取得 CPython/四个 wheel：保留包内全部许可、原生及传递组件通知，不凭本草案镜像或重分发。维护路径不包含 Pillow 或 eSpeak MSI，不使用上游权重。 |

放行需要：发布主体批准适用主体、地点、许可权利（尤其语音转发）及可执行的终端用户/分销条款，采集并保留经过批准的条款版本和同意证据；保留具体构建、依赖、许可及哈希；确认隐私/安全、出口合规及违约通知责任；经独立的**同一版本**安装、清理及真实 GPU 验收后另行授权发布。不要以测试通过替代合规，也不要为任何一方接受条款。
