# AetherHub｜个人模型生产出口策略（独立加固）

模型登记仍可保存严格格式的 `openai-compatible` 自定义 HTTPS 地址，但生产传输只接受运维明确批准的固定预设。即使自定义地址文字等于某个固定预设也不批准；请切换明确的预设并重新审阅当前修订。元数据探测 (`CORE_MODEL_SERVICES_TRANSPORT_ENABLED`)、个人推理 (`CORE_MODEL_SERVICES_INFERENCE_ENABLED`) 和登记分别开关，前两项仍默认关闭。服务器对已存储但未批准外发的服务返回 409 `model_provider_origin_unapproved`，不会查询该目标的 DNS、解密该次调用所需的密钥或建立连接。

开启任一出站功能要求同时配置以下白名单变量。个人账户可登记多个服务，各有独立的服务商、加密 Key 与模型；用户登记不会改变部署白名单。

| 变量 | 要求 |
| --- | --- |
| `CORE_MODEL_SERVICES_EGRESS_POLICY` | 必须恰好等于 `approved-presets-v1`。 |
| `CORE_MODEL_SERVICES_APPROVED_PRESETS` | 非空批准预设子集，逗号分隔、不允许重复、空格或通配符，例如 `hops,k1kn,openai,deepseek`。 |
| `CORE_MODEL_SERVICES_DENIED_CIDRS` | 非空，最多 32 个规范 IPv4/IPv6 网络前缀，逗号分隔；拒绝重复、空格、主机位、零长度、IPv4-mapped IPv6 等非规范写法。实际部署的已批准规则必须覆盖全部运维/自有公网，包括当前已知的 `43.142.18.248/32`；不要只填写示例或遗漏新增地址。 |

固定地址：`hops` → `https://hopsapi.com/v1`；`k1kn` → `https://api.k1kn.com/openai/v1`；`openai` → `https://api.openai.com/v1`；`deepseek` → `https://api.deepseek.com`。元数据只使用 `GET /models`，推理只使用相应固定 `POST /chat/completions`。Key、TLS 主机和 HTTP 路径不会改绑到其他预设。所有 DNS A/AAAA 结果在拨号前逐个判定；出现内部、保留、IPv4-mapped 或额外禁止范围时，拒绝全部答案，不任选其他地址。通过时只对已审核列表中的一个数值地址建立单次 TLS 连接并核对固定源主机，不走代理，不跟跳转，不重试。

`CORE_MODEL_SERVICES_TRANSPORT_MODE=system-https-v1` 是显式个人服务模式，使用系统 DNS 和系统 HTTPS 信任库，不作为旧 relay 的故障回退；不能混挂 relay 或启用平台共用服务。MVP 部署只选 `hops`，代码仍从已登记的服务商目录构造部署白名单。新增 OpenAI 兼容服务商要审核规范域名与路径并加入目录；Claude、Gemini 等不同原生协议要先加入相应适配，再允许出站。

> [!IMPORTANT]
> 应用白名单不是主机防火墙。部署保留现网控制，只给 Core 所需的出站能力，不变更宿主 DNS、防火墙及其他工作负载的访问权限。已有 relay 的独立出口要求不变。
