# 主电脑聊天存储 · chat-history-v1

适用于 AetherHub 2.0 `email-cookie`。旧 `cookie` / `public-bearer` 环境保留原平台聊天接口与行为。2.0 的同名会话路径只转发到主电脑，旧写入请求按新契约校验失败，`/api/chat/capabilities` 在 2.0 不可用。模型推理继续调用 `POST /api/model-inference`，保存与推理由浏览器分别确认。

## 浏览器接口

同源会话 Cookie。写请求带精确 `Origin`。以下路径均带 `/api` 前缀，响应为 `Cache-Control: no-store`。设备从 `GET /api/nodes` 选择，候选必须是在线 Windows amd64，并在心跳中已明确声明 `chat-history-v1`。

| 方法与路径 | 参数或 JSON 请求 | 成功响应 |
| --- | --- | --- |
| GET /chat/primary-device | 无 | 200，带 `X-Chat-Primary-Device: required`，JSON 为 `{"node_id":null,"status":"unbound"}` 或 `{"node_id":"node_…","status":"available"}` |
| PUT /chat/primary-device | `{"node_id":"node_…"}` | 200 同上。重复选择同一台且仍可用会保留正在处理的操作 |
| DELETE /chat/primary-device | 无正文 | 204。重复解绑仍是 204 |
| GET /chat/conversations?assistant=gpt | 可选 `limit`、`cursor` | 200 `{"items":[摘要],"next_cursor":null}` |
| POST /chat/conversations?assistant=gpt | `{"operation_id":"op_create_1","title":"例：旅程规划"}`，`title` 可省略 | 201 摘要 |
| GET /chat/conversations/c_example?assistant=gpt | 可选 `limit`、`cursor` | 200 摘要字段加 `messages` 数组及 `next_cursor` |
| PATCH /chat/conversations/c_example?assistant=gpt | `{"operation_id":"op_rename_1","expected_version":2,"title":"新标题"}` | 200 摘要 |
| POST /chat/conversations/c_example/messages?assistant=gpt | `{"operation_id":"op_append_1","expected_version":1,"messages":[{"role":"user","content":"示例消息"}]}` | 200 摘要 |
| DELETE /chat/conversations/c_example?assistant=gpt | `{"operation_id":"op_delete_1","expected_version":3}` | 204 |

主电脑状态为 `unbound`、`available`、`offline`、`paused`、`disabled`、`revoked` 或 `expired`。解绑及更换保留原机历史。PUT 只接受当前账号拥有的节点，无法使用其他账号的节点 ID。

浏览器先 GET 主电脑状态，确认响应头为 `required` 再启用历史读写。上表六个会话请求均发送一个 `X-Chat-Primary-Device` 请求头，值为该次操作此前核对的 `node_id`，格式为 `node_` 加 48 位小写十六进制。Core 在同一执行锁内从账号绑定快照校验此值并入队。已绑定时，缺失、空值、重复、逗号合并、格式错误、他人设备或任何不匹配均返回 `409 chat_primary_changed`，不入队，错误响应不含绑定信息。未绑定时返回 `409 chat_primary_required`。鉴权、非法载荷和设备可用性约束继续适用。

以下示例省略同源会话 Cookie。读取主电脑的 `200` 响应包含

```http
HTTP/1.1 200 OK
X-Chat-Primary-Device: required
Content-Type: application/json

{"node_id":"node_0123456789abcdef0123456789abcdef0123456789abcdef","status":"available"}
```

该浏览器的列表请求为

```http
GET /api/chat/conversations?assistant=gpt HTTP/1.1
Host: aetherhub.example.test
X-Chat-Primary-Device: node_0123456789abcdef0123456789abcdef0123456789abcdef
```

另一浏览器改绑后，上述请求返回 `409` 与 `{"error":{"code":"chat_primary_changed","message":"Primary device has changed"}}`。浏览器保留草稿并重新核对绑定，由用户确认在新主电脑发起新操作，旧请求不得自动改投。请求头只用于 Core 浏览器接口校验，不进入持久层、日志或机器协议。

所有会话请求必须显式指定 `assistant`，允许 `gpt`、`gemini`、`claude`、`general`。会话 ID、消息 ID、操作 ID 均为 1 到 128 个 ASCII 字母、数字、下划线或连字符。操作 ID 由调用方生成，每个账号和助手内唯一，建议随机 UUID。版本是 1 到 9007199254740991 的整数，新建隐含以不存在为前置条件并返回版本 1。追加、重命名、删除须带当前 `expected_version`。标题为非空白、最多 240 UTF-8 字节，显式提供时原样保存。创建省略标题时由设备生成默认标题。标题和正文均禁止 NUL 字符。

列表默认 20、上限 50，按最近更新时间降序且以 ID 稳定区分同一时刻。详情消息默认 10、上限 20，从最早消息开始按追加顺序分页。`cursor` 为节点生成的 1 到 512 个 Base64URL 字符（无填充），严格限于当前账号、助手、操作和（详情）会话。游标无效或失效时从第一页重新读取。`next_cursor:null` 表示无下一页。追加接受 1 到 2 条消息，角色为 `user` 或 `assistant`。追加和详情回执的单条正文均为非空白，最多 24 KiB（24576 UTF-8 字节，含边界）。24577 字节的追加返回 400 `invalid_chat_request`，24577 字节的详情回执返回 400 `invalid_chat_result`。按 JSON 解码后的正文计字节。浏览器写入请求整体最多 256 KiB，其中绑定请求最多 512 字节。

存档格式与能力名沿用 `chat-history-v1`，已有存档原样读取。原来仅支持 16 KiB 的节点和 Core 使用同一个能力名。启用长消息前，须将 Core 与当前及候选主电脑上的 Windows Node 升级至支持 24576 字节的版本。回退时，可暂停聊天存储并保留原机资料和绑定。已有超过 16 KiB 的消息须用支持 24 KiB 的客户端和 Core 读取，不裁切或降级改写存档。

摘要示例

```json
{"id":"c_example","assistant":"gpt","title":"旅程规划","version":2,"created_at":"2026-12-26T08:00:00Z","updated_at":"2026-12-26T08:01:00Z"}
```

详情分页中的消息示例

```json
{"id":"m_example","role":"user","content":"示例消息","created_at":"2026-12-26T08:01:00Z"}
```

## Windows 节点协议

基础版与 CUDA 版均可在本机用户明确启用后，经 `POST /api/node/heartbeat` 声明 `chat-history-v1`。暂停和本机关闭功能时立即停用处理并取消当前轮询，恢复后先重新发送含所选能力的心跳。处理前再次检查本机启用、连接状态和命令截至时间，临时数据随取消清除。

在 `email-cookie` 环境，已鉴权且本次明确声明能力的在线 Windows amd64 设备会在心跳响应中同时收到 `account_id` 与 `chat_primary`。例如，`{"node_id":"node_…","status":"online","expires_at":"2027-01-02T08:00:00Z","heartbeat_interval_seconds":15,"account_id":"cha_…","chat_primary":true}`。Core 根据设备凭据对应的有效账号派生标识。同一账号原机重配得到同一标识。未指定该设备为主电脑时 `chat_primary` 为 `false`。暂停、未声明能力、旧会话模式以及公开接口、浏览器接口和其他设备动作省略这两个字段。已撤销、已过期或未授权凭据按机器协议拒绝。心跳请求仅接受能力列表，禁止客户端提供账号标识。

轮询与结果路径使用独立节点 `Authorization: Bearer nkey_…` 和精确 `Origin`。拒绝 Cookie、`Sec-Fetch-*`、`Node-Lease` 和 URL 查询。仅当前生效主电脑能领取，单台至多一个轮询和一个已领取操作。命令仅领取一次，切断连接后由浏览器按原操作 ID 确认重试。

`POST /api/node/chat/poll` 接受 `{}` 或 `{"wait_seconds":15}`，整数 0–15，默认为 15。请求最多 128 字节。无操作时返回 204，有操作时返回 200 和如下命令。

```json
{"request_id":"chreq_…","account_id":"cha_…","assistant":"gpt","operation":"append","conversation_id":"c_example","operation_id":"op_append_1","expected_version":1,"messages":[{"role":"user","content":"示例消息"}],"expires_at":"2026-12-26T08:01:20Z"}
```

`account_id` 是 Core 从已验证账号和租户派生的稳定不透明标识（`cha_` 加 64 位小写十六进制）。节点在首次轮询前从已鉴权的心跳响应取得标识及主电脑状态，每条命令的标识须与心跳一致。本机存储按该标识与 `assistant` 隔离，操作 ID 的去重记录也位于该作用域。Core 在 poll 和 result 时重新验证当前主电脑绑定、能力、凭据及账号。每条命令的固定字段是 `request_id`、`account_id`、`assistant`、`operation`、`expires_at`，其余字段按操作出现：

| operation | 附加字段 | 成功 `result` |
| --- | --- | --- |
| list | `limit`，可选 `cursor` | `{"items":[摘要],"next_cursor":null}` |
| get | `conversation_id`、`limit`，可选 `cursor` | 摘要字段加 `messages`、`next_cursor` |
| create | `operation_id`，可选 `title` | 摘要 |
| append | `conversation_id`、`operation_id`、`expected_version`、`messages` | 摘要 |
| rename | `conversation_id`、`operation_id`、`expected_version`、`title` | 摘要 |
| delete | `conversation_id`、`operation_id`、`expected_version` | `{}` |

`POST /api/node/chat/result` 最多 2 MiB。成功提交使用 `{"request_id":"chreq_…","result":{…}}`，失败使用 `{"request_id":"chreq_…","error":{"code":"version_conflict"}}`。Core 校验领取凭据、绑定、原浏览器会话、截止时间、操作对应的结果形状、助手、会话 ID 及写入版本。接受回执返回 204。未知、未领取、过期、已消费或已撤销请求返回 404 `chat_request_gone`。回执中禁止任意错误文字、路径、命令或额外字段。

节点须先检查操作 ID 是否已成功执行，再检查当前版本。同 ID、同规范化请求返回原成功响应（包括已经删除的会话）。同 ID 不同请求返回 `operation_conflict`。新操作版本应与当前版本精确相等，冲突时返回 `version_conflict`，原内容保留。写入、版本增长与成功操作记录需原子落盘，落盘确认后才能回报成功。Core 超时、取消或重启后不重放，在节点已领取时也无法撤回本机已提交的写入。针对不明确结果，浏览器确认仍选中原主电脑后可手动复用同一操作 ID 和原字段。

## 错误与重试

错误格式为 `{"error":{"code":"chat_device_unavailable","message":"Primary device is unavailable"}}`。

| HTTP | code | 处理方式 |
| --- | --- | --- |
| 400 | `invalid_chat_request`、`invalid_chat_result`、`invalid_cursor` | 修正字段、分页或回执 |
| 401 | `unauthenticated`、`node_authentication_required` | 重新取得对应凭据 |
| 403 | `origin_forbidden`、`node_transport_required` | 修正入口、Origin 或传输 |
| 404 | `not_found`、`chat_request_gone` | 无权访问、会话不存在，或回执已失效 |
| 409 | `chat_primary_required` | 选择已启用且在线的 Windows 主电脑 |
| 409 | `chat_primary_changed` | 拒绝旧操作，重新核对主电脑并保留草稿 |
| 409 | `chat_device_not_eligible` | 选择已启用且在线的 Windows 设备 |
| 409 | `version_conflict`、`operation_conflict`、`chat_poll_active` | 版本冲突时刷新会话并保留草稿，操作冲突时使用新操作 ID，节点只保留一个轮询 |
| 413 | `chat_payload_too_large` | 减小请求或回执 |
| 429 | `chat_relay_busy` | 退避重试；写入请求重用原 ID 和原字段 |
| 502 | `chat_device_failure` | 本机存储失败，设备端排查；保留草稿 |
| 503 | `chat_device_unavailable`、`nodes_unavailable`、`chat_relay_unavailable` | 检查主机在线、暂停和授权状态 |
| 504 | `chat_device_timeout` | 结果未确认；刷新或手动使用原操作 ID 重试 |

节点可回传的失败码仅为 `not_found`、`invalid_cursor`、`version_conflict`、`operation_conflict`、`chat_device_failure`。主电脑状态变更、暂停、失效或浏览器会话撤销会阻断未领取请求与在途回执。Core 单实例仅在有限内存中转，持久层只保存绑定元数据。聊天标题与正文不作为运行记录、日志、监控或队列数据。
