# AetherHub｜固定 GPU 验收任务

**当前仅具备操作员预约、授权与审查工作流；默认禁用，未开放云端派发。** holdlab 是 CPU 主机；一次本机 CUDA 计算只证明本机 GPU，不证明 Modal 的账单、时限、部署或释放。没有可独立验证的云供应商回执适配器时，Core 拒绝启用生产派发，不会以模拟结果替代。

## 试跑边界

- 固定矩阵 CUDA 程序只用于本机验收或协议 fixture；常量输入 `[[1,2],[3,4]]`、`[[5,6],[7,8]]`，固定正确输出 `[[19,22],[43,50]]`。Core 固定 CUDA 源摘要，不接受代码、终端命令、镜像、账号密钥、任意云 API/域名或客户数据。唯一获授权的 Modal 租用只预留给 [真实 LiveTalking](livetalking-trial.md)，不能用于矩阵。本文的 Modal 标识仅用于保留协议，不是远端签发许可。
- 最新授权是 **GPU 程序执行不超过 30 秒**，并确认冷启动、执行、回收、CPU/RAM、税费、汇率和附加费的**完整最坏总价不超过 ¥20（2000 分人民币）**。供应商账单窗口与程序执行窗口独立；账单时间可超过 30 秒。Core 5 秒派发边界、45 秒就绪窗口、90 秒资源保护租约不是账单保证，需要供应商官方能力与独立核验。
- 预约不扣站内点数、不消耗供应商配额、不分配 GPU。环境每数据库命名空间只保留一个预约，取消、过期、异常、重启或结案也不重置。禁止用不同环境重开绕过唯一授权。

## 浏览器（指定操作员）

同源授权参见 [集成协议](integration.md)。`GET /api/runtime.gpu_job_available` 只表示已配置操作员可以预约，不表示供应商已启用。`gpu_trial_available` 保持 `false`。`CORE_GPU_OPERATOR_USERNAME` 要求当前已核验的私有账号名，不能仅从租户或客户端头部派生。

| 方法 | 行为 |
|---|---|
| `GET /api/gpu/jobs` | `{items:[job]}`，只读本操作员预约 |
| `POST /api/gpu/jobs` | `{confirm:true}` + 唯一 `Idempotency-Key`。首次 201，同键重放 200；另建返回 409 |
| `GET /api/gpu/jobs/{id}` | 作业视图：`id,status,created_at,updated_at,reservation_expires_at,lease_expires_at?,dispatch_deadline?,startup_deadline?,billing_deadline?,stop_requested_at?,release_verified,error?` |
| `POST /api/gpu/jobs/{id}/stop` | 无分配前取消，否则记录首次停止请求；重复请求不延时、不声称释放 |

`RESERVED → CLAIMED → DISPATCHED` 不代表设备已运行；`CANCELED/EXPIRED` 不补发试跑名额。已经授予派发的任务，没有证据时进入 `RECONCILING`，不是成功或零成本。可信证据通过独立审核后才可返回 `result:{source:"modal-gpu",device,matrix}`，及可用的 `execution_started_at,execution_finished_at,billable_started_at,released_at,actual_total_fen`。如执行超过 30 秒或已验证成本超过上限，仍待复核，不标记通过。`release_verified` 与消费是否结案是两项不同状态。

## 独立可信操作员 Worker（非浏览器）

专用 `Authorization: Bearer <worker-secret>`，不接受浏览器会话、Cookie、query/JSON 凭据、Origin 别名或授权请求头别名。公网写入用精确配置的 `Origin`。有租约的接口另外要求**单个** `GPU-Lease` 请求头；代理只在精确机器路由保留该头，仍剥离全部 `X-Aether-*`，不得在日志、URL 或客户端存储记录凭据。Core 使用摘要持久化，机器密钥仅由操作者从受保护文件配置。

| 方法 | 行为 |
|---|---|
| `POST /api/gpu/worker/claim` | `{}`，成功返回 `{job,lease_token}`，无可领取任务 204。只取一次，不自动重入队 |
| `GET /api/gpu/worker/jobs/{id}` | 持对应租约读状态，含独立派发、准备、资源期限 |
| `POST /api/gpu/worker/jobs/{id}/begin` | 固定 `{provider:"modal",workload_sha256,quoted_total_fen,execution_timeout_seconds:30}`，确认租约覆盖完整 90 秒后事务内记派发意图，成功只一次返回 `{job,dispatch_id}`。丢失回复或过时均不能开始分配。 |
| `POST /api/gpu/worker/jobs/{id}/receipt` | `dispatch_id,outcome,resource_id?,release_receipt_id?,execution_started_at?,execution_finished_at?,billable_started_at?,released_at?,actual_total_fen?,device?,matrix?`。`outcome` 为 `completed`、`stopped`、`uncertain` 或明确未提交的 `not_dispatched`；到期后的不明状态不可清成未提交 |

Worker 报告中的供应商 ID、实际金额和时间都只是主张。真实核验依赖独立的权威供应商证据，不能读取任意 URL 或以未经验证的进程退出/控制台截断/HTTP 取消响应当作停止计费。缺少费用回执时保持待对账；可以区分已验证的资源释放与未知的实际账单。相同已核验回执重放不会结算两次；冲突回执不能覆盖。

部署评估须先证明身份、受权 workspace、固定代码、最坏含税总价、实际执行、供应商释放/停费，再决定能否启用。工作站执行器和可用性见 [WORKSTATION.md](../services/worker/gpu/WORKSTATION.md)；更通用的生命周期和设备隔离见 [供应商契约](../services/worker/GPU_PROVIDER_CONTRACT.md)。
