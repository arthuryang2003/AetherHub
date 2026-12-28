# AetherHub 上海内测接手指南

更新于 2026-12-28。面向接手开发、验证和发布的 Agent。先读 [开发约定](../AGENTS.md)、[最新验收](../PROGRESS.md)和[部署手册](../deploy/v2/README.md#公网-ip-内测)。

## 从哪里开始

- 当前开发分支为 `main`。在已有 `AetherHub` 目录运行 `git status -sb`、`git worktree list`、`git log -3 --oneline`，核对工作区和未提交改动。发布分支的 17 个提交已快进合入主线。原工作树已撤下，无须另行合并。多管理员上线前的 Git 标签为 `ip-invite-20261228`，对应 `16d9705`。
- 本机的 `本地资料/接手资料/` 保存交接提示词、验收截图和校验表。内测客户端在 `本地资料/IP-内测-1228/`。这些本机专用资料和 `.aether/` 均由 Git 忽略，不随克隆分发。
- 内测入口为 [HTTPS 站点](https://43.142.18.248/)。443 是默认端口。18443 仍是旧服务，两个入口各有用户数据。暂时不绑定域名。原有网关还承载 WebSocket、健康检查和存档接口。
- 新邮箱在发码前填写一次性邀请，既有账号留空即可。未填邀请时仅向已注册邮箱投递，接口统一返回受理。真实发信使用腾讯云 SES。
- [积分与账单](https://43.142.18.248/dashboard/wallet) 中的「管理员操作」提供签发邀请码、点数码和撤销普通账号。只有文件配置的主管理员能在「管理员管理」添加或移除其他管理员。目标邮箱必须已注册。禁止把邮箱、授权材料或会话写入公开文档。

## 代码与测试

| 任务 | 入口 |
| --- | --- |
| 邮箱发码与注册 | `apps/web/app/email-dialog.tsx`、`api-client.ts` 和 Core 的 `email_auth_http.go`、`email_auth_store.go` |
| 管理员与钱包 | `apps/web/app/points-wallet.tsx`，`services/core/internal/core/` 下的 `email_admin.go`、`wallet.go`、`registration.go` |
| 接口与隔离 | [2.0 契约](../contracts/aetherhub-2.0-core.md)、[OpenAPI](../contracts/openapi.yaml)、[安全边界](../SECURITY.md) |
| Windows 本机 | [节点入口](../apps/node/internal/nodeendpoint/README.md)，IP 专用构建标签为 `aetherhub_node_ip_test`。桌面 GUI 另加 `aetherhub_node_gui` |
| 发布 | `deploy/v2/compose.domain.yaml` 加 `compose.ip.yaml`，`deploy/v2/Caddyfile.ip`、`deploy/Caddyfile.v2-routes` 和 `deploy/v2/package-stage.py --ip-test` |

1. 在 `services/core` 运行 `go test ./...`。另用独立、可丢弃的 PostgreSQL 实例创建 `aetherhub_v2`，仅为测试进程设置 `CORE_EMAIL_TEST_DATABASE_URL`，执行 `go test ./internal/core -run '^TestPostgresEmail' -count=1`。未提供该变量时集成测试会跳过。禁止连接线上数据库做测试。
2. 按 [前端手册](../apps/web/README.md) 配置本地模拟服务和 `.next-p3-review`。在 `apps/web` 运行 `npm.cmd test`、`node test/browser/v2-smoke.cjs --invite-entry` 和 `node test/browser/v2-smoke.cjs`。模拟断网场景有预期的连接中断日志，以断言和进程退出码为准。
3. 线上构建目录为 `.next-deepaichain-release`，后端地址为 `http://core:8080`，不能用本地模拟构建替换。当前服务使用 Linux amd64 Core、Node.js 22 及 Next.js 16.5.3。不得把 `.env`、密钥、会话、一次性代码或私有测试客户端放进提交。

## 上线检查与回退

当前部署 Web 构建 ID 为 `rqEEEvxQ0C-C2PYIMsWMO`。Core SHA-256 为 `ac0d07963bd882bed8a5efad2c65c516268ad2cf768690afa5e13a91a8c9eeb2`。匿名访问首页、钱包页面和能力接口应返回 200，匿名访问 `/api/wallet`、`/api/owner/email-admins` 应返回 401。管理员名单只供主管理员使用。

如需回退，先核对在线版本、最近变更和活跃任务，保留现版构建与配置。按部署手册成套恢复同一次备份中的 Core、Web 和 Compose 配置，仅重建这两个服务，保留数据库和原有代理。角色使用可选 JSON 字段，旧版不识别委派权限。再次升级前由主管理员核对名单。

## 验收边界

真实邮箱注册和 Windows CLI 的 CPU 摘要任务在邀请基线阶段完成。当前管理员版本的权限流程使用隔离 PostgreSQL 和浏览器夹具验证，实际站点已检查授权记录和匿名访问控制。仍待真实账号确认管理页面、桌面 GUI 手动启动后的任务回执。未验证公网 GPU 或付费模型服务。
