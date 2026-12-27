# AetherHub｜模型生产出口策略

模型登记仍可保存严格格式的 `openai-compatible` 自定义 HTTPS 地址，但生产传输只接受运维明确批准的固定预设。即使自定义地址文字等于某个固定预设也不批准；请切换明确的预设并重新审阅当前修订。元数据探测 (`CORE_MODEL_SERVICES_TRANSPORT_ENABLED`)、个人推理 (`CORE_MODEL_SERVICES_INFERENCE_ENABLED`) 和登记分别开关，前两项仍默认关闭。服务器对已存储但未批准外发的服务返回 409 `model_provider_origin_unapproved`，不会查询该目标的 DNS、解密该次调用所需的密钥或建立连接。

开启任一出站功能要求同时配置以下白名单变量。个人账户可登记多个服务，各有独立的服务商、加密 Key 与模型；用户登记不会改变部署白名单。

| 变量 | 要求 |
| --- | --- |
| `CORE_MODEL_SERVICES_EGRESS_POLICY` | 必须恰好等于 `approved-presets-v1`。 |
| `CORE_MODEL_SERVICES_APPROVED_PRESETS` | 非空批准预设子集，逗号分隔且无重复、空格和通配符。三渠道样例为 `hops,openai,gemini`。 |
| `CORE_MODEL_SERVICES_DENIED_CIDRS` | 非空，最多 32 个规范 IPv4/IPv6 网络前缀，逗号分隔；拒绝重复、空格、主机位、零长度、IPv4-mapped IPv6 等非规范写法。实际部署的已批准规则必须覆盖全部运维/自有公网，包括当前已知的 `43.142.18.248/32`；不要只填写示例或遗漏新增地址。 |

固定地址包含 `hops` 的 `https://hopsapi.com/v1`、`openai` 的 `https://api.openai.com/v1`、`gemini` 的 `https://generativelanguage.googleapis.com/v1beta`，以及历史个人预设 `k1kn` 的 `https://api.k1kn.com/openai/v1` 和 `deepseek` 的 `https://api.deepseek.com`。元数据使用固定 `GET /models`，HopsAPI 加固定的 `protocol=openai-completions` 筛选。Gemini 使用 `POST /models/{model}:generateContent` 与 `x-goog-api-key`，其他已适配预设使用 `POST /chat/completions` 与 Bearer 认证。每批 DNS 地址全部通过审核才会对单个数值地址建立 TLS 并核对固定主机。运行时禁止代理、重定向与重试。

`CORE_MODEL_SERVICES_TRANSPORT_MODE=system-https-v1` 是显式个人服务模式，使用系统 DNS 和系统 HTTPS 信任库。平台付费使用隔离中继。两侧未设置 profile 的中继只接收 `hops`。要放行 OpenAI 或 Gemini，两侧分别设置 `CORE_MODEL_RELAY_PRESET_PROFILE=official-text-v1` 和 `RELAY_PRESET_PROFILE=official-text-v1`，并各自批准对应的固定预设。该 profile 只接收 `hops`、`openai`、`gemini` 的子集。Core 和中继分别校验 DNS、TLS 信任和目的地。应用最多等待 95 秒，中继套接字寿命上限为 110 秒。

> [!IMPORTANT]
> 应用白名单不是主机防火墙。部署保留现网控制，只给 Core 所需的出站能力，不变更宿主 DNS、防火墙及其他工作负载的访问权限。已有 relay 的独立出口要求不变。
