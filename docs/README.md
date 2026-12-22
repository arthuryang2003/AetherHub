# AetherHub｜文档索引

| 我要做什么 | 维护入口 |
| --- | --- |
| 开始开发、确认职责与 PR 规则 | [开发规范](../AGENTS.md)（工作流程）、[系统架构](../ARCHITECTURE.md)（模块边界）、[产品定义](../PROJECT.md)（范围与决策约束） |
| 开发 Web、Core 或节点的算力功能 | [模块分工](../ARCHITECTURE.md#多人开发的模块边界)与[联合验收](../ARCHITECTURE.md#自有算力联合验收)；字段、错误和状态查 [节点契约](../contracts/nodes.md) 与 [OpenAPI](../contracts/openapi.yaml)；账号对话和钱包查 [对应契约](../contracts/chat-wallet.md) |
| 安装、联调或准备发布 | [本地开发](../README.md)、[节点安装](../apps/node/README.md)、[节点部署验收](../deploy/README.node-cuda-candidate.md)、[私有预览](../deploy/README.preview.md)、[公网部署](../deploy/README.public-ip.md) |
| 核对状态和实际证据 | [进度与交接](../PROGRESS.md) 记录当前状态；[2026-12-22 候选报告](testing/2026-12-22-user-owned-compute.md) 记录当次环境、结果和限制；[变更记录](../CHANGELOG.md) 记录用户可见变更 |
| 查询为什么做这个选择 | [自有算力 ADR](adr/0001-user-owned-gpu.md)、[安全边界](../SECURITY.md) |

历史参考：[旧 WebRTC 与原型计量说明](archive/legacy-livetalking.md)、[旧管理员候选](../deploy/README.live-media-candidate.md)、[旧试用契约](../contracts/livetalking-trial.md)。这些不是正式 GPU 调度或回退手册。
