# AetherHub 2.0 服务器部署与隔离验收

默认的隔离 Compose 项目只监听服务器的 `127.0.0.2:56443`。使用独立 PostgreSQL 卷、内部 CA、只收 `@example.test` 的 Mailpit。测试邮箱不向外转发。禁用 GPU、真实模型推理及平台模型扣费。切勿把这套网关、邮件、账号或数据库转接公网。独立域名服务器使用下方的[生产发布](#生产发布)流程。

## 构建

1. 在干净工作树中安装锁文件确定的 Web 依赖。在 `apps/web` 设置 `CORE_URL=http://core:8080`、`NEXT_PUBLIC_AUTH_MODE=email-cookie`、`NEXT_PUBLIC_DISABLE_STUDIO=1`、`NEXT_PUBLIC_PUBLIC_BEARER=0`、`AETHER_WEB_DIST_DIR=.next-deepaichain-release`，运行 `node node_modules/next/dist/bin/next build --webpack`。
2. 将 Linux amd64 静态二进制放入仓库根目录的 `.aether/server-bin/`。在 `services/core` 设置 `CGO_ENABLED=0 GOOS=linux GOARCH=amd64`，分别运行 `go build -trimpath -buildvcs=false -o ../../.aether/server-bin/api ./cmd/api` 和 `go build -trimpath -buildvcs=false -o ../../.aether/server-bin/aetherhash ../../deploy/aetherhash.go`。另放入经上游校验的 Mailpit v1.27.8 Linux amd64 可执行文件 `mailpit`。
3. 在仓库根目录运行 `python3 deploy/v2/package-stage.py`，核对 `.aether/v2-package.tar.gz` 的 SHA-256 后上传并解包至独立空目录。只传白名单产物，不上传开发目录、凭据、生产数据库或原生测试会话。
4. Linux 主机预置 postgres:16-bookworm、alpine:3.22、caddy:2-alpine 和与当前源码依赖匹配的两个本地镜像。Web 镜像应在 /app/node_modules 安装锁定依赖，使用 Node 22。Assist 镜像应能从 /app 启动 uvicorn 并有 services/agents/requirements.txt 的依赖。下文均在部署目录操作。首次运行 `sudo python3 init-stage.py WEB_IMAGE ASSIST_IMAGE`，替换两个镜像名。只在服务器生成独立凭据，已有目录会拒绝重复初始化。
5. 运行 `sudo docker compose -f compose.stage.yaml up -d --pull never`。使用 `sudo docker compose -f compose.stage.yaml exec -T edge cat /data/caddy/pki/authorities/local/root.crt | sudo tee stage.crt >/dev/null` 取得该环境的公开根证书。执行 `curl --noproxy '*' --cacert stage.crt https://127.0.0.2:56443/api/capabilities`。无需导入系统信任库。
6. 核验公开证书指纹后，在 `apps/node` 使用同一 Linux 目标，按 [节点文档](../../apps/node/README.md) 的隔离端点编译方法，将证书文件的单行 Base64 写入链接变量 `aetherhub/node/internal/nodeendpoint.localRootPEMBase64`，使用构建标记 `aetherhub_node_local_endpoint`。把所得 QA 二进制核对哈希后放到服务器的 `bin/qa-node`，仅用于此次验收，禁止作为下载包分发。
7. 在部署目录运行 `sudo python3 verify-stage.py`。该检查使用一次性 Linux 节点，验证邮件验证码、缺少邀请码拒绝、邀请注册、会话恢复、配对、跨租户拒绝、CPU 摘要、撤销和退出。测试数据留在隔离库。邮箱遇到 429 时等待限流周期结束，不降低生产限额。
8. 回滚本项目可运行 `sudo docker compose -f compose.stage.yaml down`，保留数据卷、私有凭据与证书。仅更新 Web 时保留上版 web 目录，切回后以 `up -d --no-deps --force-recreate web` 单独重建该服务。

## 独立的腾讯云邮件联调

联调会向真实邮箱发送验证码。需要得到收件人和部署方授权。使用 [纯文本模板](ses-login.txt) 和变量 `{{code}}`，发件地址为 `login@notify.deepaichain.net`。[HTML 版本](ses-login.html) 是备选稿。配置见 [Core 邮件说明](../../services/core/README.md)。

1. 使用 Docker Compose 2.24.4 或更新版本。在全新目录重复构建步骤 1 至 4，使用独立数据库、密钥和 CA。不要复用离线项目的目录、卷或配置。下文所有 Compose 操作都必须同时指定两个文件和独立项目名。
2. 用安全的凭据传输渠道将仅授权 `ses:SendEmail` 的专用子用户凭据分别写入 `private/keys/ses-id`、`private/keys/ses-key`。文件属主为 `65532:65532`，模式为 `0400`。避免通过命令参数、环境变量、镜像或日志传递密钥。
3. 在仅 root 可读的服务器 `.env` 中追加 `SES_TEMPLATE_ID` 和 `SES_RECIPIENT`。使用已审核的香港地域模板编号。每次只允许一个收件人。管理员阶段将收件人设为管理员邮箱，同时设置 `SES_OPERATOR_NAME=stage-operator` 和相同的 `SES_OPERATOR_EMAIL`。运行以下命令。

```sh
dc() { sudo docker compose -p aetherhub-v2-ses -f compose.stage.yaml -f compose.ses.yaml "$@"; }
dc config --quiet
dc up -d --pull never
dc ps
dc exec -T edge cat /data/caddy/pki/authorities/local/root.crt | sudo tee ses.crt >/dev/null
curl --noproxy '*' --cacert ses.crt --connect-to 127.0.0.2:56443:127.0.0.2:57443 \
  https://127.0.0.2:56443/api/capabilities
```

4. 确认无 Mailpit，只有网关发布在服务器回环 `127.0.0.2:57443`，客户端保持原始 HTTPS 来源 `https://127.0.0.2:56443`。仅为本轮客户端核验并信任此环境的 CA。不要在本项目运行面向 Mailpit 的 `verify-stage.py`。Core 使用额外网络访问 SES，该网络自身不限制出站目的地。
5. 验证名单外邮箱发码返回 400。管理员用真实收件验证码登录，签发一个一次性邀请码并退出。把 `SES_RECIPIENT` 换成已授权的新用户邮箱，删除两个 `SES_OPERATOR_*` 配置项。用 `dc up -d --no-deps --force-recreate --pull never core` 切换阶段，保留数据库。再次核对收件限制。用新用户真实验证码和邀请码注册，核对会话、余额、节点配对和任务回执，撤销测试设备并退出。不要保存明文邀请码、验证码或会话。
6. 停用时用 `dc down` 保留数据卷。按保留策略回收权限与测试数据。联调环境不得接入公网。

## 生产发布

域名包面向一台新的 Linux amd64 主机，入口固定为 `https://deepaichain.net`，使用 `tencent-ses`。主机需具备 Docker Compose v2 和 Python 3.10+。使用前核实域名接入资格、服务器和出站网络、DNS 回退值、独立凭据备份和数据库恢复路径。已有网关的主机须另行评审 [域名路由](../Caddyfile.v2) 和 [公共规则](../Caddyfile.v2-routes)，避免抢占监听端口。

1. 完成构建步骤 1、2，省略 Mailpit。运行 `python3 deploy/v2/package-stage.py --domain`。核验 `.aether/v2-domain.tar.gz` 的 SHA-256 后，在新主机专用空目录解压。检查 Docker 项目 `aetherhub-domain` 和对应数据卷均未被占用。不要加载旧主机的数据库、测试 CA、`.env` 或测试账号。
2. 由凭据管理工具通过受保护的标准输入向 `sudo -n python3 -I -B init-domain.py` 传递一个 JSON 对象。四个字段都为字符串，`operator` 是管理员邮箱，`template` 是已批准模板编号，`ses_id` 和 `ses_key` 是仅可发信的专用凭据。不要把明文对象写入文件、命令行或日志。首次生成的 `.env` 与 `private` 只在主机受控存储并独立备份。切勿重新初始化存量部署。
3. 运行 `sudo docker compose -f compose.domain.yaml --profile public config --quiet`。用 `sudo docker compose -f compose.domain.yaml up --build -d` 启动数据库及应用，默认不启动网关。Web 和 Assist 的构建分别从锁定依赖和指定版本的需求文件安装软件。核对构建来源、镜像摘要、数据库迁移和应用状态。此时不应有任何本项目的主机端口映射。
4. 域名与证书签发条件就绪后，在授权的发布窗口切换解析，核对 A、AAAA 与入口地址，使用 `sudo docker compose -f compose.domain.yaml --profile public up -d` 在专用主机启用 80、443。验证公网证书、首页、工作台和能力接口，检查匿名会话拒绝。管理员真实收信后创建邀请，使用另一个邮箱从浏览器新注册并核对积分。原隔离环境的邀请和登录状态不会迁移。
5. 域名包默认关闭模型推理、平台模型计费和 GPU，没有挂载公开下载目录。按[节点发布说明](../../apps/node/README.windows-base-release.md)单独完成最终条款、签名、审批和分发配置，再从新站点下载、配对，验收同一设备的本机任务回执。不可用测试 CLI 或旧站点安装包替代。
6. 首次切换如需回退，用 `sudo docker compose -f compose.domain.yaml --profile public stop edge` 暂停新入口，恢复原 DNS 记录并复核旧站。保留新项目的数据卷和凭据。在已有用户写入时先完成数据核对，再决定兼容回滚或前向修复。
