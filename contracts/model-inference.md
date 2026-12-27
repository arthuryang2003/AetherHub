# AetherHub｜统一文字推理

`POST /api/model-inference` 接受 `{purpose,model_service:{scope,service_id,model_id,revision},consent,idempotency_key,messages:[{role,content}],conversation_id?,authorization?}`。支持 `chat`、文案 `copy`、台词草稿 `livetalking_text`。三个用途共用身份校验、供应商适配、额度和结算。2.0 模板运行仍走免费的 `/api/runs`，显式模型草稿走统一推理接口。

- Chat 接受 1–9 条消息，从 `user` 开始并结束，与 `assistant` 交替。单条最多 24 KiB UTF-8，合计 60 KiB。文案、台词和登记测试各接收一条不超过 4,000 UTF-8 字节的用户文本。HTTP JSON 上限 384 KiB，回复上限 24 KiB。固定预设的对话最多请求 4,096 输出 Token，其余用途最多 600。平台预算可进一步压低该上限。Core 添加固定系统指令，只发送此次明确选择的文字和上下文。历史转发继续走主电脑内存转发。
- `personal` 逐次使用 `consent:true`，也可持会话授权继续同一选择。个人 Key 可能产生供应商账单，Core 的推理流程不读写积分钱包。200 为 `{text,usage?,wallet_points_charged:0}`。登记页 `POST /api/model-services/{id}/test` 使用 `{model_id,revision,consent:true,idempotency_key,text}`。
- `platform` 先对 `POST /api/model-inference/authorizations` 提交明确同意、`conversation_id`、同一模型引用、`price_version` 和 `max_charge_minor`。平台推理正文继续传 `consent:true`，并附 `authorization:{id,price_version,max_charge_minor}`。个人授权省略 `price_version` 并提交 `max_charge_minor:0`。授权最长 30 分钟且不超过当前会话有效期，换选型、配置、价格或会话令牌后须重新授权。授权上限按每次请求复用，每轮使用新幂等键。[完整示例与错误码](aetherhub-2.0-core.md)。
- `idempotency_key` 为 `mi_` 加 12 位小写十六进制 UTC Unix 毫秒、再加 18 个随机字节的 36 位小写十六进制编码。首次受理时允许过去 24 小时到未来 5 分钟。同账号、同租户、同键同内容返回 409 `model_dispatch_used`，改变内容返回 409 `idempotency_conflict`。两者都应查询旧键。只有确认提交受理事务的原处理请求可出站，外部调用最长 95 秒，全程无自动重试或备用来源。
- `GET /api/model-inference/{key}` 只查当前账号与租户的原始回执。顶层状态为 `pending`、`confirmed`、`unknown`，平台加 `billing`，个人加 `wallet_points_charged:0`。平台的 `pending`、`pending_review` 保留冻结且 `charged_minor:null`，`settled` 返回实际用量和扣款，`released` 退回冻结且 `charged_minor:0`。已受理请求约 105 秒仍无终态即显示未知。确认拒绝立即解冻，缺少或矛盾的用量、超额用量及不明确结果等在核实期后解冻。回执不保存或重放回答。个人用量和回执保留 30 天，平台回执随账务保存。
- 全局受理上限为每账号 6 次/分钟、72 次/滚动 24 小时、同时 1 次，每命名空间 30 次/分钟、1,200 次/滚动 24 小时、同时 6 次。平台另限账号与模型的 UTC 日请求数和预算。预算包含当日已结算消费和仍冻结的请求。

OpenAI 原生使用 `max_completion_tokens`，`completion_tokens` 已含推理 Token。HopsAPI 使用宣告 `openai-completions` 的模型，按 `max_tokens` 和兼容的 `usage`。Gemini 按 `candidatesTokenCount + thoughtsTokenCount` 统计输出，缓存 Token 已包含在输入中。Core 核对用量组成与总量，费用在价格版本两项乘积求和后除以 1,000，再向上取整到 1 minor。[OpenAI 文档](https://developers.openai.com/api/reference/resources/chat/subresources/completions/methods/create) · [Gemini 文档](https://ai.google.dev/api/generate-content) · [HopsAPI 文档](https://docs.hopsapi.com/en/docs/openai)。

平台 Gemini 当前只受理稳定型号 `gemini-2.5-flash-lite` 的文字请求。请求显式设为一条候选、`thinkingBudget:0`，由预算确定 `maxOutputTokens`。Developer API REST 文档将 `maxOutputTokens` 描述为候选上限。Google 的型号文档说明 Flash-Lite 默认关闭思考，平台思考指南明确说明该型号可设零关闭。`gemini-2.5-pro` 的思考不能关闭。Gemini 3 的 `thinkingLevel` 表达思考强度，`minimal` 也可能产生思考 Token。Core 对这些型号、未审查型号和滚动别名隐藏消费目录项，授权及受理返回 `503 platform_model_unavailable`。个人 Gemini 继续按原参数使用，模型登记及管理员历史价格仍可读。平台收到有效用量后，还要核对候选加思考的合计上限与冻结金额。输入按 UTF-8 字节和封装开销预留，结算以供应商用量为准。合计越界、缺失或矛盾的用量进入 `pending_review`，按核实期释放冻结。[Gemini REST](https://ai.google.dev/api/generate-content) · [Developer API 思考参数](https://ai.google.dev/gemini-api/docs/thinking) · [Google Cloud 思考指南](https://docs.cloud.google.com/gemini/platform/models/capabilities/thinking) · [Flash-Lite 型号与定价](https://ai.google.dev/gemini-api/docs/models/gemini-2.5-flash-lite)。

Google 的 Developer API 型号页注明，Gemini 2.5 系列访问限过去有活跃使用的用户。隔离测试的合成型号只验证接口与账务。平台真实调用仍取决于获准项目的型号访问权限。[Flash-Lite 型号访问说明](https://ai.google.dev/gemini-api/docs/models/gemini-2.5-flash-lite)。

浏览器断线与账务结算可以重叠。Core 已取得完整、可信且在冻结范围内的用量时，按受理时的价格版本结算一次，即使原连接已关闭。断线后丢弃正文，回执可返回 `confirmed` 与 `billing.status:"settled"`。确实未取得用量时，回执保留 `unknown` 与 `pending_review`。客户端仍使用原键查询，不能自动重发。

持久化字段和回退办法见[钱包契约](chat-wallet.md)和 [Core 运行手册](../services/core/README.md#20-统一模型与平台计费)。
