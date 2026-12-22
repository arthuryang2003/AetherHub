# AetherHub｜数字人控制台与媒体适配

## 本地原型的验证范围

Node.js 22 提供独立来源的嵌入页面和 LiveTalking 适配器，无额外 npm 依赖。本地预览用浏览器语音，不支持时静音演练；不读取麦克风、摄像头或外部直播账号。

## 完整平台架构扩展方向

补齐站内 WebRTC 直连及 TURN 中继、重连鉴权、合成标识、会话终止与算力释放凭证。打断只终止发言；平台停止须撤权并回收资源。试用与付费分别计量，不接公开直播推流。

## 启动与隔离

从本目录运行 `npm.cmd start`，测试用 `npm.cmd test`。单独打开 `http://127.0.0.1:3001` 只显示待机页面，须由 `http://localhost:3000` 的主站发送状态。两个主机名必须不同，以隔离 Cookie。

| 配置 | 说明 |
|---|---|
| `HOST`、`PORT` | 默认 `127.0.0.1`、`3001` |
| `PLATFORM_ORIGIN` | 允许嵌入的精确来源，默认 `http://localhost:3000` |
| `STUDIO_ACCESS` | 本地 `both`；镜像默认 `public` 只提供页面，`private` 只提供内网接口 |
| `RUNTIME_SECRET` | 与 Core 一致，留空拒绝内部调用 |
| `LIVETALKING_URL` | 可信内网 HTTP(S) 来源，不含路径或凭据。已配置不保证媒体连通 |
| `STUDIO_STATE_PATH` | 默认 `data/studio-runtime.json`，单进程会话绑定和停止记录 |

非本地环境拆分公开与私有实例。仅私有实例持有密钥和上游地址，仅允许 Core 访问并限制出站；使用 HTTPS 和独立域名。状态卷不得在未核对存量会话时删除或切换上游，不支持多副本共享协调。

## 上游会话

公网真实试用另外需要 [已授权资源、ICE 及素材清单](LIVETALKING_TRIAL.md)。HTTP 信令接通不等于浏览器收到了真实音视频，也不代表供应商已释放算力。
[LiveTalking 固定版本](https://github.com/lipku/LiveTalking/tree/6bdf4ddb889e2667508541f2515a756537fc901b) 的代码许可不覆盖模型、形象和声音。`/offer` 返回的 `sessionid` 仅在服务端绑定任务，浏览器只收 SDP 应答。`/human` 使用 `echo` 播报，`/interrupt_talk` 打断。

每个任务最多尝试一次 offer。响应丢失仍可能已分配会话。停止先持久撤权；从未尝试 offer，或固定版本的同一私有引擎对已绑定会话明确返回 `code: -1, msg: "session not found"` 时，才返回 `released:true` 和首次观察时间 `released_at`。`interrupt_talk` 成功仅代表停止播报，不代表会话消失；浏览器关闭、超时、上游迁移或未知响应不得推定完成释放。此回执证明的是该引擎不再登记媒体会话，不证明 GPU 云已经停费。不要在同一个配置地址下使用负载均衡或动态切换引擎。
