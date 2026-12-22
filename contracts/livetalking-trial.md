# AetherHub｜LiveTalking 公网演示与限额真实试用

免费浏览器演示独立：原创动画、字幕和可用的设备内语音；无远端任务、媒体上传、GPU 分配或扣点。旧版 SSH 私有 Studio 不变。

## 自建本机工作站试用：默认关闭

仅经核验操作员可创建；单个命名空间永久一个试用槽位，关闭、超时、重启、收据丢失均不重置。显式同意发送播报文字，文本只在进程内短时存在；不保存文本、音频、帧或录屏。不宣称供应商收费、WebRTC、写实神经模型或云 GPU。无模拟、预录、CPU 回退、任意服务地址或代码。配置 `CORE_LIVE_TRIAL_MODE=local-workstation`、`CORE_LIVE_TRIAL_OPERATOR_USERNAME`、`CORE_LIVE_TRIAL_WORKER_TOKEN_FILE`（受限绝对路径）必须同时设置，且要求公网 bearer 模式；公网默认全部未设置。启用还必须设置 `CORE_LIVE_TRIAL_ARM_UNTIL_UTC=YYYY-MM-DDTHH:MM:SSZ`，API 启动时绝对时间必须在未来且最多 4 分钟。未配置、畸形、超窗或已过期都不开放试用，不影响免费功能。重启使用原截止时间、不延长已持久化租约或恢复播放；到点只允许已授权的停止、状态查看和收据清理。展示可用仅表示配置和账号资格，不代表 worker 已连接或 GPU 通过。

浏览器：同源 bearer、写请求精确 Origin；不接受跨租户资源。启用只影响 `digital-human`：

| 路由 | 数据与行为 |
| --- | --- |
| `GET /api/runtime` | `first_party_live_trial_available` 仅配置的操作员可为真。 |
| `POST /api/runs` | `mode:"live-trial"`、实例 ID、`consent:true`、`budget_points:0`、`permissions:["media"]`、有效 `Idempotency-Key`。首次 201，原键一致重放 200，其他键因单槽位 409；关闭返回 503 `first_party_live_trial_unavailable`，不改任务账本。 |
| `GET /api/live-trial` | `{items:[...]} `，核验该任务原始账号和租户，最多一条。即使新试用被禁用，原操作员仍可看历史状态或停止；不能恢复播放。 |
| `GET /api/live-trial/{id}` | `{id,instance_id,mode,status,created_at,startup_deadline?,execution_deadline?,stop_requested_at?,worker_release_reported_at?}`；不投影到普通 `/runs` 列表、详情或 SSE。 |
| `GET /api/live-trial/{id}/stream` | `application/x-ndjson`，仅挂一次；`PENDING`、`PREPARING`、`RUNNING` 可首次挂载；断开即撤权停止，不能重连或回放。 |
| `POST /api/live-trial/{id}/speak` | `{text}`，最多 120 Unicode 字符，带 `Idempotency-Key`；返回 `{utterance}`。从不自动重试。 |
| `POST /api/live-trial/{id}/interrupt` | `{}`，带 `Idempotency-Key`；返回更大的 `{utterance}`，拒绝旧代媒体，不停止任务。 |
| `POST /api/live-trial/{id}/stop` | `{}`，幂等；撤回权限，返回当前状态，不代表已回收。 |

流事件：`{type:"state",status}` 周期重复（约 2 秒心跳）；`{type:"reset",utterance}` 初次或改代抛弃旧帧和已排队音频；`{type:"media",utterance,seq,jpeg,pcm,sample_rate:16000}`；`{type:"end",utterance}` 仅表示该次播报完成。代号严格递增，初次空流和停止时 flush-only 可用 `0`；终止不接收更多媒体。每段特别要求一帧 320×180 JPEG（原始 ≤20 KiB）和一段固定 3200 字节 16 kHz 单声道 PCM signed 16-bit little-endian，以 Base64 成对传输；100 ms，`seq` 每代从 1 起，每次试用最多 300 段。整段入站 JSON ≤32 KiB；缓冲队列满或读端太慢时撤权，不重放。`STOPPING`、`STOPPED`、`RECONCILING`、`EXPIRED` 或异常 EOF 必须清空播放器。浏览器在 HTTP 控制返回后把已知 `utterance` 作为下界，拒绝可能早于返回已经在网路途中的旧帧。

## Worker

固定同源 HTTPS，单独 `Authorization: Bearer ...`，精确 Origin 写入；只允许任务相关机器路由的 `Live-Lease`。不得转发浏览器 Cookie、把秘钥放进 URL/输出或自动重试。

1. `POST /api/live-trial/worker/claim {}` → 204 或 `{run_id,lease_token,startup_deadline,execution_timeout_seconds:30,provider:"local-workstation"}`，一次；无领取自动重试。未领取 2 分钟过期，成功领取后启动窗口最多 45 秒，且不能晚于绝对启用截止时间。
2. 后续 `/api/live-trial/worker/{run_id}` 既需原机器 bearer 又需 `Live-Lease: <lease_token>`。`POST /ready {}` 仅一次，返回 `{run_id,status,execution_deadline}`，Core 从接受 ready 起最多 30 秒且不晚于绝对启用截止时间，工作站仍强制本地子进程及时结束，不能仅依赖请求钟。
3. `GET /command` → `{type:"idle"|"speak"|"interrupt"|"stop",utterance,text?,execution_deadline?}`。只有 `speak` 带文字；重复 GET 不重复播报，worker 按代号去重。`POST /chunk` 带同一代号和 JSON 媒体字段（无 `type`）；204 接受，409 旧代或顺序错误，410 已关闭。`POST /end {utterance}` 同代结束，204。接收过快 429；不允许重新提交。规范 Caddy 仅对方法/路径精确匹配透传任务头。
4. `POST /receipt {outcome:"released",released_at:<RFC3339>}` 或 `{outcome:"uncertain"}`，用于本机退出报告，不是供应商证据。失联或超时暂停所有媒体、进入 `STOPPING`，宽限 5 秒后没有信息则 `RECONCILING`；只能同一租约补报告，不能重新领取。API 重启的原租约不可继续送媒体；轮询返回 stop，持久槽位保留。

## 云端仍关闭

唯一 Modal GPU 额度保留真实 LiveTalking，不用于矩阵。开启之前还需经协调书面放行、已核验镜像及约束、执行硬上限 30 秒、包含冷启动/执行/回收等在内最坏不超过 ¥20，以及独立释放/计费证据。当前 Core 没有云端分配或升格 worker 自述为供应商回执的路径。参见 [固定验收](gpu-lifecycle.md)。
