# Windows 聊天存储协议适配

`aetherhub/node/internal/chatbridge` 消费 Core 的 `chat-history-v1` 命令，使用 `chathistory.Open` 打开当前授权账号的固定本机存档。基础版和 CUDA 版共用此接口。协议和存档见 [Core 契约](../../../../contracts/chat-history-v1.md) 和 [本机存档](../chathistory/README.md)。

## 客户端接线

主包用 [nodeendpoint](../nodeendpoint/README.md) 的 `Origin`、`VerificationURI` 和 `NewClient` 接入普通设备 API。保留配对响应与 GUI 打开地址的精确比对。设备心跳沿用普通客户端的 72 KiB 和 8 秒限制。

1. 本机用户明确启用聊天存储后，在 `POST /api/node/heartbeat` 的能力列表中声明 `chatbridge.Capability`。在可信 HTTPS 响应中检查 200、当前设备 ID、`online`、设备授权截止时间和心跳间隔，并读取 `account_id` 和 `chat_primary`。使用 `*bool` 解码 `chat_primary`，使缺失值显式可见。建立聊天授权要求 `chat_primary == true` 且 `account_id` 为 `cha_` 加 64 位小写十六进制。Core 在 `email-cookie` 下为本次明确声明能力的可用授权设备提供这两个字段。心跳请求只带能力列表，收到的聊天命令只用于匹配已确认的账号。
2. 以当前授权的设备令牌构造 `NewHTTPTransport`，每个凭据或账号生命周期使用独立的传输、状态和上下文。状态回调应返回并发安全、即时的 `DeviceState` 快照。`Authorized` 表示最新可信心跳确认该设备可用且仍是主电脑，`ExpiresAt` 取当前凭据和有效宿主授权中较早的截止时间。
3. 在独立工作协程中运行桥接，宿主继续按期发心跳。本机暂停、关闭存储、凭据或账号变更、授权撤销、解绑、设备失联及心跳失效时，立即使快照失效、取消聊天上下文并等待 `Run` 退出。`Run` 返回 `ErrInactive` 后停止聊天轮询，等新心跳再次确认主电脑资格后才启动新生命周期。`ErrRunning` 表示同一个桥接实例已有工作协程。

```go
transport, err := chatbridge.NewHTTPTransport(currentCredential.Token)
if err != nil {
    return err
}
bridge := chatbridge.New(transport, currentDeviceState)
err = bridge.Run(chatContext)
```

## 传输与取消

| 路由 | 请求上限 | 请求时限 | 成功响应 |
| --- | --- | --- | --- |
| `POST /api/node/chat/poll` | 128 B，固定 `{"wait_seconds":15}` | 20 秒及授权截止时间 | 204 表示无待处理操作。200 返回至多 256 KiB 的原始 JSON |
| `POST /api/node/chat/result` | 2 MiB，回执原样发送 | 8 秒、命令和授权截止时间三者中最早者 | 204 表示 Core 已接受 |

- 两条路由都使用设备 Bearer、精确 `Origin`、HTTP/1.1 和严格 TLS。禁用自动重放、重定向、Cookie、环境代理、压缩和连接复用。请求只带固定路由及允许的头。
- 命令校验原始字节的 UTF-8、JSON 类型、精确字段名和重复键，核对账号绑定、操作参数和命令截止时间。Core 当前的命令期限最长 20 秒，依赖 Core 与设备时钟准确。
- 正常满 15 秒的空轮询立即续接并重置退避。提早返回的空轮询、无效命令和暂时传输失败按 250 毫秒至 5 秒退避。401、403、解绑导致的 404 以及已知主电脑不可用响应结束当前桥接，由宿主根据后续心跳恢复。
- 404 `chat_request_gone` 表示该条回执失效。网络中断和其他不明回执丢弃当前请求，只从下一次轮询接收新请求。浏览器明确重试时可在新请求中复用原操作 ID、版本及载荷，由存档返回原提交结果。只读取受限的错误码，正文、标题、设备令牌和服务端诊断文字不进入日志。
- 取消传播到轮询、存档和回执。取消时已完成的原子提交仍保留，正在执行的同步 DPAPI 或文件系统调用需返回后方可继续取消流程。

## 验证与回滚

在 `apps/node` 对 `./internal/nodeendpoint ./internal/chatbridge ./internal/chathistory` 运行离线构建、`go vet` 和测试。测试进程的临时目录、缓存及日志放在 `internal/nodeendpoint/.aether/verify/`。传输和桥接使用独立临时回环端口、合成设备凭据和夹具证书。存档用例在临时 NTFS 目录验证 Windows DPAPI。后续主包接线及真实隔离 Core/Caddy 验收使用独立的联调实例。

回滚时取消运行中的桥接，等待退出并通过宿主心跳撤下聊天存储能力。保留本机格式 1 的存档目录和已提交回执。恢复能力后通过同一可信账号标识重新打开存档。
