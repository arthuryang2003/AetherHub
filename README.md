# AetherHub｜自有算力应用平台

**文档入口：** [开发规范](AGENTS.md) · [产品定义](PROJECT.md) · [系统架构](ARCHITECTURE.md) · [当前进度](PROGRESS.md) · [文档索引](docs/README.md)

## 正式算力架构（目标，尚未上线）

应用商店的 GPU 应用默认只调度用户自己绑定的节点，不租用云端 GPU。Windows/Linux 节点通过浏览器登录并授权，随后用独立设备凭证主动连接站点。以 LiveTalking 为首个应用：网页发起和控制会话，节点执行 CUDA 渲染并回传媒体；服务器管理账号、应用目录、调度、受控 API 和必要的媒体转发，不执行渲染。

找不到本账号可用的兼容节点时，提示安装、绑定或恢复节点；不自动转向其他账号、云算力、CPU 或演示。独立的浏览器免费演示不会派单。节点协议不依赖桌面界面或设备形态，后续硬件盒子沿用相同授权、能力登记和会话协议。

[自有算力联合验收](ARCHITECTURE.md#自有算力联合验收) · [当前交付状态](PROGRESS.md)。

## 本地原型的验证范围

商店、客户实例、任务、模拟账本与站内工作台可在本地联调。停止任务保留配置。默认使用单机状态文件，可选 PostgreSQL 仅保存原型状态。

## 其他平台扩展方向

更广泛的账号身份验证、应用审核及更多类型的节点应用可以单独演进。现有非现金积分不等同于真实支付；自有设备的 GPU 执行不会产生平台租赁费用。

## 本地启动与验证（开发环境）

目录里的文案和数字人分别用于观察表单提交与持续交互，不代表商店的品类范围。演示时可先用“给一款户外水杯写商品介绍”查看推荐与预填，再对比下列控制台操作。完成后切换商户，核对另一账户是否能看到刚才的实例和账单。仓库接入可用 `https://github.com/assafelovic/gpt-researcher` 测试公开元数据初筛。


Windows 需要 Node.js 22、Go 和 Python 3.9+。在仓库根目录打开 PowerShell：

```powershell
Copy-Item .env.example .env  # 可选，默认不连接外部服务
.\scripts\dev.ps1
```

打开 http://localhost:3000 。使用 `merchant-a` / `merchant-a-demo` 登录；切换到 `merchant-b` / `merchant-b-demo` 可验证商户乙不会看到商户甲的实例与历史。固定账号与演示钱包仅用于本地，不应将该环境开放到公网。

1. 从应用商店打开 **数字人直播工作台**，创建直播间并保存商品与话术。
2. 在独立控制台内点击播报，查看原创建模动画、字幕和浏览器语音；也可打断。试播不创建账单。可用语音取决于浏览器和系统。
3. 选演示模式，确认权限和本场预算后启动，观察运行费用；点击平台的 **紧急停止**，然后打开任务和账单查看记录。
4. **商品文案** 提供可直接使用的文案；本地原型使用模板，不会调用付费模型（设置模型变量也不会开启公开平台的 K1KN 调用）。管家只推荐和预填，不会启动任务。开发者接入只查 GitHub 元数据并生成配置草案，不执行外部代码，也不会自动发布。

也可使用开发用 Compose：在 `.env` 中填入仅用于开发的高随机度 `RUNTIME_SECRET`，执行 `docker compose --env-file .env -f deploy/compose.yaml up`。Compose 只将 Web 和 Studio 发布到本机环回地址；数据库账本和正式部署拓扑不是此 Compose 的目标。

## 服务器内部试用（不对公网）

私有预览使用独立的 PostgreSQL、API、Worker、Gateway、助手和 Studio 运行组件。管理员通过 SSH 隧道授权访问；这里的本地演示账号不能用于服务器。离线预览不使用付费模型或真实支付。需要 HopsAPI 时由运维以单独的可选配置启用。访问、打包、运维和边界见 [内部试用部署说明](deploy/README.preview.md)。

## 历史私有预览：上游 LiveTalking 适配

[旧 WebRTC 适配和原型积分口径](docs/archive/legacy-livetalking.md)仅供历史参考，不是应用商店的自有节点启动方式或回退方案。现行设计见 [系统架构](ARCHITECTURE.md)。

## 目录与验证

| 目录 | 用途 |
|---|---|
| `apps/web` | Next.js 应用商店、直播工作台、任务、账单、开发者接入 |
| `apps/studio` | 独立源直播控制台、LiveTalking 适配 |
| `apps/node` | Windows/Linux 节点客户端、设备授权与本机应用执行 |
| `services/core` | Go 控制面，负责租户、实例、预算和任务生命周期 |
| `services/agents` | FastAPI 管家、接入分析、话术生成 |
| `contracts` | OpenAPI、服务端与 iframe 桥接约定 |
| `agents/livetalking` | 内置应用的集成预览清单，不是已签名发布包 |

在各模块目录单独运行检查：Core 与 Node `go test ./...`、`go vet ./...`；Studio `npm test`；Web `npm ci` 后运行 `npm test`、`npm run typecheck`、`npm run build`；助手安装测试依赖后运行 `python -m pytest`。上述开发检查不能替代真实数据库、节点或 GPU 验收。

[节点模块](apps/node/README.md)中的现有运行说明以其标注版本为准；CPU 节点不是正式 GPU 客户端。节点 0.2 的安装、驱动兼容性和下载校验以通过验收后的发布说明为准。


## 模块说明

[主站](apps/web/README.md) · [数字人控制台](apps/studio/README.md) · [核心服务](services/core/README.md) · [辅助服务](services/agents/README.md) · [原型接口](contracts/integration.md)

共享代码时排除实际环境变量文件、本地状态、缓存与依赖目录。不得将演示账号或未签名镜像用于生产。
