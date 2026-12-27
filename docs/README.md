# AetherHub｜文档索引

| 我要做什么 | 维护入口 |
| --- | --- |
| 开始开发、确认职责与 PR 规则 | [开发规范](../AGENTS.md)（工作流程）、[系统架构](../ARCHITECTURE.md)（模块边界）、[产品定义](../PROJECT.md)（范围与决策约束） |
| 查 2.0 需求决策、架构边界与验收矩阵 | [AetherHub 2.0 需求决策、架构边界与验收矩阵](aetherhub-2.0-requirements-and-acceptance.md)（五轮讨论最终收敛版，**整体与用户验收仍未完成**，终验矩阵由终审统一勾选；含强制邀请制与腾讯云 SES、个人加密 Key 与平台模型双供给、OpenAI/Gemini 原生与 HopsAPI 兼容渠道、实际 Token 按模型计费、免费 CPU 与无 CUDA 本机 CPU Agent 独立验收、浏览器临时聊天与主电脑 DPAPI 历史、四视口、证据分级及外调/上线分别授权） |
| 查统一模型服务与纯 CPU / 可选扩展节点边界 | [第二阶段：统一模型服务与纯 CPU / 可选扩展节点边界](phase-2-infrastructure.md)（目标设计与环境/授权分级；CUDA/GPU 后置为可选扩展） |
| 查 Windows 客户端条款与隐私草案（仅内部审阅） | [Windows 客户端使用条款草案（中英）](windows-node-terms.draft.zh-en.md)、[Windows 客户端与模型服务隐私说明草案（中英）](windows-node-privacy.draft.zh-en.md)（**未批准发布，禁止分发**；内测确认不等同批准草案或具体包） |
| 开发 Web、Core 或节点的模型与设备功能 | [模块分工](../ARCHITECTURE.md#多人开发的模块边界)；接口字段、错误和状态查 [OpenAPI](../contracts/openapi.yaml)、[模型服务契约](../contracts/model-services.md)、[模型推理契约](../contracts/model-inference.md)、[节点契约](../contracts/nodes.md)、[主电脑聊天契约](../contracts/chat-history-v1.md) 与 [钱包/对话契约](../contracts/chat-wallet.md) |
| 安装、联调或准备发布 | [本地开发](../README.md)、[节点安装](../apps/node/README.md)、[节点部署验收](../deploy/README.node-cuda-candidate.md)、[私有预览](../deploy/README.preview.md)、[公网部署](../deploy/README.public-ip.md) |
| 核对状态和实际证据 | [进度与交接](../PROGRESS.md) 记录当前状态；[2026-12-22 候选报告](testing/2026-12-22-user-owned-compute.md) 记录当次环境、结果和限制；[变更记录](../CHANGELOG.md) 记录用户可见变更 |
| 查询为什么做这个选择 | [自有算力 ADR](adr/0001-user-owned-gpu.md)、[安全边界](../SECURITY.md) |

历史参考：[旧 WebRTC 与原型计量说明](archive/legacy-livetalking.md)、[旧管理员候选](../deploy/README.live-media-candidate.md)、[旧试用契约](../contracts/livetalking-trial.md)。这些不是正式调度或回退手册。
