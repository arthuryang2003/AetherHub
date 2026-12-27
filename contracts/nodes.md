# AetherHub｜出站自有节点 0.2

Windows / Linux amd64 节点主动向 [既有 HTTPS 入口](https://43.142.18.248:18443/) 出站，使用平台证书信任；不开端口、不提权、不自启，不接受任意命令、工具、外部模型、下载执行、文件路径或 URL。配置的文件所有者及仍有效的自助／邀请注册成员只可配对、查看和操作自己的设备，每账号最多 8 台。默认 `CORE_NODE_ENABLED=0`；启用须在 public-bearer 模式配置已验证的 `CORE_NODE_OPERATOR_USERNAME`。该配置不是所有者专用 GPU 开关；成员可运行自己拥有的 GPU 上的固定应用，不获供应商、模型或管理权限。撤销成员同步撤销其全部节点凭据及未领取的已授权配对。

## 下载

`GET /api/node/downloads`（可匿名）默认为空；正式 Windows v2 仅公布经独立批准的元数据，安装包最多 16 MiB，旧 ZIP 或 Linux 包不是此公网发布入口。正常自助或邀请注册、未被停用的用户（及既有节点所有者）登录后，可从 `GET /api/nodes/capabilities` 看到测试版本，匿名不见。测试版独立 schema 4 在 v2 字段之外增加 `unsigned:true`、`terms_size_bytes` 和 `distribution_policy:"active-registered-opt-in-v1"`。浏览器收到未签名和策略标记。测试发布须独立锁定新多用户策略、包与最终条款字节；旧单账号批准和清单无效，配置与正式 v2 互斥。

Windows 的唯一字节入口是登录后 `GET /api/node/downloads/windows`：先获取 `/terms`，再同源 POST `/consent` 绑定该账号、包、条款与清单（测试版另须 `unsigned_risk_accepted:true`），最后获取并校验完整 EXE。保持有权状态时可重新下载，同意不会变成一次性票据，不允许静态旁路或 Range。测试名固定为 `aether-node-windows-amd64-cuda-unsigned-test.exe`，不签名、不更改系统防护；SHA-256 仅证明收到的字节一致，不证明发布者信任、许可或批准。

2.0 `email-cookie` 仅提供内测。匿名目录只返回 `{"downloads":[],"internal_test_only":true}`。只有邀请注册生成的有效账号、保留资格的既有 2.0 注册账号和已获准的节点操作员可以从会话能力接口看到包信息，或者读取条款、记录同意和取包。此模式下获批的基础版、CUDA 版和独立 CUDA 未签名测试版均带 `channel:"internal-test"`。基础版和签名 CUDA 版保留独立批准与签名审核，Core 额外检查嵌入证书表。旧会话模式沿用前述发布和授权流程。

## 配对、状态与撤销

机器请求 POST 必须精确 `Origin`，无 Cookie、无浏览器会话、无查询凭据。`ndev_`/`nkey_`/`nlease_` 后为 48 小写十六进制字符，服务端持久化各自带域的摘要。不把浏览器 Bearer 交给 CLI。

| 接口 | 行为 |
|---|---|
| 机器 `POST /api/node/device/start` | `{name,platform:"windows"\|"linux",arch:"amd64",version}`。201 `{device_secret,user_code,verification_uri,expires_at,interval_seconds:5}`。用户码为 `XXXXX-XXXXX`，5min 过期；CLI 仅向终端展示用户码与不含任何码的固定 `/?node=pair` 地址。 |
| 浏览器 `GET /api/nodes/capabilities` | `{pairing_available,tasks_available,task_kinds,gpu_platforms,downloads}`，有效注册账号和配置的文件所有者在节点启用时可用；其他账号保持 false。 |
| 浏览器 `POST /api/nodes/pair/inspect` | `{user_code}`，查看该设备名称、平台、版本与过期时间，无副作用；确认后才批准。 |
| 浏览器 `POST /api/nodes/pair/approve` / `/cancel` | `{user_code}`，授权绑定当前已验证用户和租户。只返回状态，无秘密。取消不回收他人的节点。 |
| 机器 `POST /api/node/device/poll` | `{device_secret}`。200 `{status:"pending"\|"approved"\|"expired"\|"denied",node_id?,node_token?,expires_at?}`；低于 5s 429。只有第一次被准许的领取返回节点 Bearer，丢回包不重领/不自动重配。 |
| 机器 `POST /api/node/heartbeat` | 节点 Bearer；`{capabilities:[固定能力]}`（整组替换；缺省清空），返回 `{node_id,status,expires_at,heartbeat_interval_seconds:15}`。最后心跳 45s 后不算在线。令牌最多 30d，无自动续命。 |
| 机器 `POST /api/node/{pause,resume,logout}` | `{}`，节点 Bearer。暂停清未领取任务，未结任务进入待核；继续需新心跳；logout 撤销节点凭据。 |
| 浏览器 `GET /api/nodes` | 符合条件账号自身 `{items:[{id,name,platform,arch,version,status,last_seen_at?,expires_at,capabilities,busy}]}`，状态 `offline,online,paused,revoked,expired`。 |
| 浏览器 `POST /api/nodes/{id}/revoke` | `{}`，204，撤销令牌并禁止旧租约提交。不能把网络失联/撤销宣称为远端进程得到可验证回收。 |

## 应用商店默认 GPU 路径：LiveTalking

匿名 `GET /api/capabilities` 的 `owned_gpu_available` 仅指自有 GPU 会话路由已启用，不表示用户的设备或下载包已就绪；账号优先发布保持 false。`GET /api/apps` 中的 `livetalking` 是固定注册应用：`execution:"user_node"`、`capability:"livetalking-cuda-v1"`、`kind:"live"`、价格/预算/服务费均为 0。运行端是原创 CUDA 角色 + 离线中文语音，不是上游神经渲染权重；无试用开窗、租卡、积分、云端或 CPU 回退。独立免费演示不触发节点会话。旧 `digital-human` 实例可用于历史兼容，但不列入普通商店。配置自有节点的 Core 不挂载历史 GPU/trial 路由，拒绝同时启用这些历史提供方。

### 浏览器（已验证 public-bearer 会话）

| 方法及路径 | 请求 / 结果 |
|---|---|
| `POST /api/apps/livetalking/sessions` | 只接受一个合法 `Idempotency-Key`、`{}` 或 `{node_id}`。同一登录凭据内同参数重放 200、首次 201、参数不同 409。只选择本人及本人租户的在线、未暂停、凭据有效且声明固定 GPU 能力的空闲节点。显式选定不回退；自动取按节点 ID 字典序先到的空闲设备。409 区分 `NO_ELIGIBLE_NODE`、`NODE_UNAVAILABLE`、`NODE_BUSY`、`APP_SESSION_ACTIVE`。 |
| `GET /api/apps/livetalking/sessions` | `{sessions:[...]}`，仅本人/租户当前会话和待释放记录，可在刷新后查询、停止。 |
| `GET /api/app-sessions/{id}` | 返回状态快照；本人重新登录后也可凭 ID 查看 15min 内的短期历史（不包含在列表中）。 |
| `POST /api/app-sessions/{id}/speak` | `{text}`，纯文本不得为空白或含控制字符，最多 120 个 Unicode 码点且最多 600 UTF-8 字节；不截断。推进代次并排队最新发言，返回状态。 |
| `POST /api/app-sessions/{id}/interrupt` | `{}`：推进代次、清除旧媒体，返回状态。 |
| `POST /api/app-sessions/{id}/stop` | `{}`：请求停止控制与转发，返回状态，不代表本地进程已退出。 |
| `GET /api/app-sessions/{id}/stream` | 原发起登录凭据仅可附着一次，15s 内附着；请求端断开/取消即终止。`application/x-ndjson`，禁缓存、禁缓冲。不得重连同一 ID；不得携带机器凭据或查询参数。 |

状态对象 `{id,app_id,execution,node_id,status,generation,release,reason?}`；ID 为 `aps_` 加 32 位小写十六进制；状态 `PENDING` → `STARTING` → `READY`，终态 `STOPPED` / `FAILED`。`release` 是 `not_claimed`、`pending`、`confirmed` 或 `unconfirmed`，只在收到精确租约的节点回执时显示 `confirmed`，不是第三方 GPU 驱动证明。其他账号资源返回 404。`speak`、`interrupt` 和媒体附着限原浏览器凭据；停止限同账号与租户。错误统一 `{error:{code,message}}`。

### 节点（精确 Origin + 独立设备 Bearer）

心跳可声明一次 `livetalking-cuda-v1`，要求 `0.2.0` 受支持平台 amd64 且节点实际探测 CUDA、离线语音与清理成功。`CORE_NODE_GPU_WINDOWS_ONLY=1` 将应用 GPU 能力和下载限制为 Windows，拒绝 Linux GPU 心跳并隐藏先前 Linux GPU 声明，不影响固定 Linux CPU 任务；`gpu_platforms` 反映当前账号的政策。Core 把它视为设备自报能力，不作为可信证明。暂停、心跳撤回能力、节点/成员撤销、浏览器退出或凭据到期都会终止。所有控制路由仅 POST、禁止 Cookie/浏览器元数据/查询参数；`Node-Lease` 仅出现在四条精确带 ID 的机器路由。

| 方法及路径 | 请求 / 结果 |
|---|---|
| `POST /api/node/session/claim` | `{}` → 204，或 `{session_id,app_id,capability,lease,lease_ms:10000,generation}`；领取一次，lease 为 `ngpu_` 加 48 位小写十六进制。 |
| `POST /api/node/session/{id}/command` | `{}` → `{lease_ms:10000,generation,command?}`，`command:{type:"speak"\|"interrupt",text?}`。非阻塞、约每 1s 轮询，只此路由续租；节点从本次请求开始保守计时、超过截止立即收尾，失败不得盲重试已有命令。 |
| `POST /api/node/session/{id}/ready` | `{}` → 204；须已进入实际本地可渲染、安全运行状态。不是续租。 |
| `POST /api/node/session/{id}/chunk` | `{type:"video"\|"audio",generation,seq,data}` → 204。请求 ≤88KiB；`data` 是标准 Base64 的 JPEG 320×180（≤64KiB）或有符号 16 位小端 PCM、16kHz、单声道（偶数字节且 ≤3200B）。其余控制对象 ≤4KiB。单代次全局序号从 1 开始严格递增，不要求固定 A/V 配对顺序。旧代次 409 `STALE_GENERATION` 可丢弃，其余鉴权/冲突/传输错误按失去控制处理。 |
| `POST /api/node/session/{id}/end` | `{reason:"stopped"\|"failed"}` → 204。仅在本地子进程与 GPU 上下文已经释放后提交；允许精确终态租约回执，不续期。 |

NDJSON 输出媒体对象与 `{type:"state",generation,status}`；空闲每约 5s 重发最近状态，无词句完成事件。发言及打断增加代次：浏览器清理声音/画面队列并丢弃旧代次；Core 清理旧队列，队列最多 8 条，队列过载会终止而非无限缓存；媒体每租约 30 条/秒、突发 12 条，超出返回 429 `APP_MEDIA_RATE_LIMIT`。最多 16 个设备保留槽，每账号最多 32 个未过期记录，容量不足返回 429 或 503（不回退）。30s 内启动完成，附着期限 15s，租约 10s 可续，不是 30s 总长；最多 10 分钟。精确终止许可返回 410 `APP_SESSION_ENDED`；机器不能通过 ID 查询别人的记录。

**运行约束：** 一个 Core API 进程，停旧再启新；不能重叠滚更。连接断开、暂停、停止、登录过期/注销、凭据被撤销时，不再保有执行许可。每节点一份工作租约（包括次要 CPU 领取），内存会话、文本、媒体、幂等键不会跨重启恢复；持久设备占用围栏在领取和续租前提交，故重启后旧 ID 无法续租且设备仍短暂不可领取。无回执时等待保守租约与清理时间，仍标记 `unconfirmed`；原生客户端必须等进程树退出才接新任务。持久围栏只在真实回执或到期后解除，不是进程执行证明。独立 TLS 夹具、实际 NVIDIA、Windows/Linux 原生包与分发签名状态分别披露；交叉编译不等于原生运行。

## 2.0 主电脑聊天存储

Windows amd64 基础版和 CUDA 版均可在本机用户启用后通过心跳声明 `chat-history-v1`。此能力独立于 GPU 和固定 CPU 任务。仅网页明确选中的当前主电脑可使用 `POST /api/node/chat/poll` 领取及 `POST /api/node/chat/result` 回报聊天操作。机器 Bearer、精确 Origin、大小限制、暂停、过期、账号隔离及六种操作的 JSON 见[主电脑聊天存储](chat-history-v1.md)。

## 固定 CPU 任务（次要兼容路径）

- 浏览器 `GET/POST /api/nodes/{id}/tasks`。创建带 `Idempotency-Key`，`{kind:"cpu-summary-v1",text}`（最多 4000 UTF-8 字节，经确认发送到自己的节点）、`{kind:"cpu-render-v1"}`（原创固定 CPU 图形）或可选诊断 `{kind:"cpu-sha256-v1"}`（已知输入的单次正确性校验，不是工作量证明或穷举）。仅声明且在线的同属节点可接受，单节点一个在途任务。最多保留 24h 左右，每节点最多 64 条；无财务账本、计费或外部模型。
- `POST /api/node/task/claim {}` → 204 或 `{task_id,kind,lease_token,lease_expires_at,text?,seed?,challenge?}`。CPU 摘要输入为纯文本；渲染器种子 0–255；诊断挑战 32 字节小写十六进制。任务 5min 未领过期，单次租约不超过 30s，暂停、取消、失联、超期后不重新派发。
- 机器 `GET /api/node/task/{task_id}` 和 `POST /api/node/task/{task_id}/complete` 需要同一节点 Bearer 与 `Node-Lease`。完成 `{outcome:"succeeded"\|"failed",summary?,png?,sha256?}`。摘要 ≤1024 UTF-8 字节、至多三行、每行是输入中按原顺序的逐字片段；PNG 严格 160×90、Base64 载荷 ≤64KiB、验证后重新编码；诊断验证收到给定挑战解码字节的 SHA-256。
- 浏览器 `POST /api/nodes/{id}/tasks/{task_id}/cancel {}`；状态 `QUEUED,LEASED,SUCCEEDED,CANCELED,EXPIRED,RECONCILING`。结果 `{summary?,png?,sha256?}` 只属于该账号与租户，摘要按纯文本显示。已领取超时或取消结果不明，不称远端回收成功，不自动再执行。文本任务完成或转终止时丢弃请求正文，结果仅在短期历史可见；不要提交机密或个人信息。
- CPU 路径不具备 GPU、Ollama 或供应商调用能力，不是商店 GPU 回退。节点私密凭据的操作系统存储和实际原生验证见节点包文档。
