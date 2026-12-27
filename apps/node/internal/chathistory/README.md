# Windows 主电脑聊天存储

`aetherhub/node/internal/chathistory` 是基础版和 CUDA 版共用的 `chat-history-v1` 本地存储包。它仅依赖 Go 标准库与 Windows 系统 API。客户端集成时，从 Core 已授权命令读取 `cha_` 加 64 位小写十六进制的稳定账号标识，按账号调用 `Open`。客户端持有主电脑授权、启用、暂停、撤销和命令截止时间的判定权。传入带截止时间的上下文，暂停或撤销时取消上下文并停止接收请求。取消发生前已提交到磁盘的写入保留原回执。

## 调用方式

```go
func saveExample(ctx context.Context, authorizedAccountID string) (chathistory.MessagePage, error) {
    store, err := chathistory.Open(ctx, authorizedAccountID)
    if err != nil {
        return chathistory.MessagePage{}, err
    }
    created, err := store.Create(ctx, chathistory.GPT,
        chathistory.Mutation{OperationID: "example-create"}, "演示会话")
    if err != nil {
        return chathistory.MessagePage{}, err
    }
    _, err = store.Append(ctx, chathistory.GPT, created.ID,
        chathistory.Mutation{OperationID: "example-append", ExpectedVersion: created.Version},
        []chathistory.NewMessage{{Role: chathistory.User, Content: "合成示例"}})
    if err != nil {
        return chathistory.MessagePage{}, err
    }
    return store.Get(ctx, chathistory.GPT, created.ID, chathistory.Page{})
}
```

调用方给每次新写入生成唯一操作 ID。结果不明时保留原操作 ID、版本和载荷并原样重试。精确重放会返回原版本和原摘要，即使此后会话已修改或删除。幂等检查优先于当前版本检查。`Rename`、`Append` 和 `Delete` 比较正整数 `ExpectedVersion`，`Create` 使用版本 0 并返回版本 1。可用助手为 `GPT`、`Gemini`、`Claude`、`General`。

| 限制 | 值 |
| --- | --- |
| 列表分页 | 默认 20、最多 50，按更新时间降序、同时间按 ID 升序 |
| 详情消息分页 | 默认 10、最多 20，按追加顺序，带当前会话摘要。按 JSON 转义后的大小保护 2 MiB 回执上限，较大的页通过 `next_cursor` 续读 |
| 游标 | 原样传回 `NextCursor`，空字符串表示结束。列表游标绑定助手的索引版本，详情游标绑定会话版本。失效时从第一页重新读取 |
| 标题 | UTF-8，最多 240 字节。创建未指定标题时使用「新对话」 |
| 追加 | 每次 1～2 条，角色 `user` 或 `assistant`。每条正文最多 24 KiB（24,576 UTF-8 字节，含上限）。Core 和网关的单条限制随相应版本生效 |
| 容量 | 每会话 2,048 条消息，每助手 256 个存活会话，写入和预留删除回执合计每助手 16,384 份。每账号解密后的 JSON 和删除预留合计最多 16 MiB |

网络适配层按 [Core 契约](../../../../contracts/chat-history-v1.md) 明确组装 JSON。列表或详情无下一页时写 `next_cursor: null`，删除成功写空对象。存储类型中的 `MessageCount`、`Sequence` 仅供本地调用。`ErrInvalidCursor` 和 `ErrStaleCursor` 映射到 `invalid_cursor`，`ErrNotFound`、`ErrConflict`、`ErrOperationConflict` 对应 `not_found`、`version_conflict`、`operation_conflict`。本机 I/O、安全路径、格式、容量和恢复失败使用 `chat_device_failure`，回执只带约定码。

## 磁盘、恢复与清除

- 固定路径为当前 Windows 用户已知文件夹 `%LOCALAPPDATA%\AetherHubChatHistory\<账号摘要>`。仅使用固定本地 NTFS。逐级钉住并检查路径，拒绝重解析点和多链接文件。新建目录及文件使用受保护的当前用户和 SYSTEM ACL。
- 当前用户 DPAPI 加密会话标题、正文、消息及会话索引、版本和成功回执。每账号和文件用途使用不同的 DPAPI 附加数据。DPAPI 的保护边界是当前 Windows 用户。同一已登录 Windows 用户下有权运行的程序可访问该用户的数据。
- 同账号的读取、写入、恢复和清除共用一个跨进程文件锁。双副本使用原子更新，经过刷新和提交记录确认才返回成功。重启时只从提交记录指向的同一代恢复，提交记录损坏或同代双副本均损坏时返回错误。上次写入结果不明时用原操作 ID 核对。测试覆盖真实进程退出及 Windows 文件替换失败。磁盘硬件故障和外部还原整套旧文件不属于自动恢复范围。
- 删除会话后，列表、读详情和自动恢复都排除该会话。为兑现原成功响应，DPAPI 加密的历史回执保留原摘要和请求指纹。会话正文随当前存档删除，旧代快照在返回成功前移除。
- 用户在本机单独确认清除时，客户端先停止受理该账号的聊天请求，再调用 `ClearLocal(ctx, authorizedAccountID)`。清除以新的空提交记录覆盖该账号的上一代，随后删除全部快照、回执和暂存文件，保留锁文件与空提交记录。凭据清理、退出配对、换机、升级及卸载由各自流程处理。本机清除走文件系统删除，无法覆盖系统备份或介质残留。
- 格式 1、原有账号绑定和 DPAPI 用途标记沿用，现有存档直接打开。Core 启用 24 KiB 前，先升级参与历史联调的 Node，以独立实例核对候选 SHA-256。存档第一次写入超过 16 KiB 后，旧版校验会拒绝读取该账号存档。需要回退时暂停旧版聊天能力并保留原机存档及原 Windows 用户，用支持 24 KiB 的 Node 恢复访问。已有长记录的存档继续使用支持 24 KiB 的 Core/Node 组合。

节点收到 24,577 字节及以上的有效追加命令时，返回固定 `chat_device_failure` 并跳过存储。存储接口直接返回 `ErrInvalid`，同一追加中的其他消息也不会落盘。命令整体限 256 KiB，以编码后的 JSON 为准。一条 24 KiB 消息即使最大程度转义仍可放入单条追加命令，两条此类消息可能超过命令上限。Core 与 Web 对接时按编码后的请求大小处理该场景，超过总包限制时用顺序的单条追加及各自的版本与操作 ID。详情按 `next_cursor` 分页至 `null`，每次回执仍限 2 MiB。

## Windows 验证

在 `apps/node` 下运行 `go build -buildvcs=false ./internal/chathistory`、`go vet ./internal/chathistory` 和 `go test -count=2 -v -timeout 90s ./internal/chathistory`。将 `TMP`、`TEMP`、`GOTMPDIR`、`GOCACHE`、`GOMODCACHE`、`GOPATH` 指向本包内的隔离验证目录。测试用合成账号及临时 NTFS 路径调用真实 Windows DPAPI，无需节点注册、GPU 或网络。
