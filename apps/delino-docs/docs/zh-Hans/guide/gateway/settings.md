# 设置参考

服务器在启动时从环境变量中读取设置。同一安装实例的所有进程应使用相同的值，更改设置后需重启进程。命令行工具的环境变量请参阅[命令参考](/zh-Hans/guide/gateway/cli)。

别名和预算等工作区设置不是环境变量。请参阅[工作区配置](/zh-Hans/guide/gateway/configuration)。

## 服务器

| 变量                                           | 默认值                        | 含义                                                                                                                                                                                                                                                                                                                                                                                                                               |
| ---------------------------------------------- | ----------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `DATABASE_URL`                                 | 必填                          | PostgreSQL 连接 URL。对于远程服务器，请添加 `sslmode=verify-full`。                                                                                                                                                                                                                                                                                                                                                                |
| `MASTER_KEY`                                   | 必填                          | [安装实例密钥](/zh-Hans/guide/gateway/installation#master-key)：以 Base64 编码的 32 个随机字节。                                                                                                                                                                                                                                                                                                                                   |
| `ADDR`                                         | `127.0.0.1:8080`              | 监听地址。容器镜像将其设为 `:8080`。                                                                                                                                                                                                                                                                                                                                                                                               |
| `TRUSTED_PROXY`                                | `false`                       | 使用最后一个 `X-Forwarded-For` 请求头中的最后一个 IP 地址来限制密码相关操作的尝试次数。仅在[可信代理](/zh-Hans/guide/gateway/deployment#tls)后部署时设为 `true`。                                                                                                                                                                                                                                                                  |
| `PUBLIC_ORIGIN`                                | 无                            | 用于指定客户端访问网关的源，可选，例如 `https://gateway.example.org`。托管[视频](/zh-Hans/guide/gateway/inference-api#operations)响应中的 `polling_url`、`urls` 和 `unsigned_urls` 链接均以此源开头。默认不设置此变量，链接为从根目录开始的相对路径，例如 `/api/v1/videos/<id>`。请使用 HTTPS，只有 `localhost` 或回环地址可以使用 HTTP。源不得包含用户信息、路径、查询或片段。值无效时，服务器将拒绝启动。需要高于 0.7.2 的版本。 |
| `REQUEST_TTL`                                  | `720h`                        | 请求详情和运行跟踪的保留时间。                                                                                                                                                                                                                                                                                                                                                                                                     |
| `USAGE_TTL`                                    | `8760h`                       | 用量记录、账单和预算告警的保留时间。                                                                                                                                                                                                                                                                                                                                                                                               |
| `AUDIT_TTL`                                    | `8760h`                       | 审计日志的保留时间。                                                                                                                                                                                                                                                                                                                                                                                                               |
| `IDEMPOTENCY_TTL`                              | `24h`                         | 请求结束后 [`Idempotency-Key`](/zh-Hans/guide/gateway/inference-api#idempotency) 的保留时间。                                                                                                                                                                                                                                                                                                                                      |
| `OIDC_ISSUER`, `OIDC_CLIENT_ID`                | 关闭                          | [使用 OpenID Connect 登录](/zh-Hans/guide/gateway/access#oidc)。两者都需设置。签发者必须使用 HTTPS，并且在启动时可访问。                                                                                                                                                                                                                                                                                                           |
| `SECRET_STORES`                                | 无                            | [密钥存储](#secret-stores)的 JSON 数组。                                                                                                                                                                                                                                                                                                                                                                                           |
| `WEBHOOKS`                                     | 无                            | [Webhook 目标](#webhooks)的 JSON 数组。                                                                                                                                                                                                                                                                                                                                                                                            |
| `STOP_ATTEMPTS`                                | `1`                           | 发送[智能体运行](/zh-Hans/guide/gateway/agent-runs#stop)停止通知的尝试次数，范围为 1 到 20。                                                                                                                                                                                                                                                                                                                                       |
| `OPENAI_BILLING`                               | 无                            | 用于[导入 OpenAI 费用](/zh-Hans/guide/gateway/usage#openai-billing)的 JSON 数组。                                                                                                                                                                                                                                                                                                                                                  |
| `MODELS_DEV_URL`                               | `https://models.dev/api.json` | 每日更新的[模型目录](/zh-Hans/guide/gateway/providers#models)的来源。可设置为镜像的 HTTPS URL，或设置为 `off` 以停止下载。                                                                                                                                                                                                                                                                                                         |
| `HYBRID`, `HYBRID_TOKEN`, `HYBRID_SIGNING_KEY` | 关闭                          | 连接到 [Gateway Cloud](/zh-Hans/guide/gateway/cloud#hybrid)。三者都需设置。                                                                                                                                                                                                                                                                                                                                                        |

保留时间使用 Go 时长格式，单位为 `h`、`m` 和 `s`，例如 `720h`。不支持以天为单位。对于仍在进行中和尚未结算的请求，网关的保留时间会更长。

`bootstrap` 仅使用 `DATABASE_URL` 和 `MASTER_KEY`。

## 遥测 {#telemetry}

| 变量                                 | 含义                                       |
| ------------------------------------ | ------------------------------------------ |
| `OTEL_EXPORTER_OTLP_ENDPOINT`        | OTLP/HTTP 收集器的基础 URL。               |
| `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` | 跟踪数据的完整 URL。其优先级高于基础 URL。 |

网关仅导出跟踪数据，且仅在设置了上述任一变量时才会导出。URL 不能包含用户名、查询字符串或片段。要获取指标，请抓取 [`/metrics`](/zh-Hans/guide/gateway/monitoring#metrics)。

## 密钥存储 {#secret-stores}

`SECRET_STORES` 用于注册网关可以读取或写入的机密。管理 API 仅接受条目名称，不接受地址或路径。

```json
[
  {
    "Workspace": "<workspace-id>",
    "Ref": "team-inference",
    "Purpose": "provider",
    "Origin": "https://api.openai.com",
    "Backend": "vault",
    "Endpoint": "https://vault.example.org",
    "Mount": "kv",
    "Secret": "team/inference",
    "Field": "value",
    "TokenEnv": "VAULT_TOKEN_INFERENCE"
  }
]
```

| 字段        | 含义                                                                                                                                                                        |
| ----------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Workspace` | 可以使用该条目的工作区 ID。                                                                                                                                                 |
| `Ref`       | 条目名称，在工作区内唯一。                                                                                                                                                  |
| `Purpose`   | `provider`：网关读取[提供商密钥](/zh-Hans/guide/gateway/providers#secret-reference)。`delivery`：网关写入[轮换后的虚拟密钥](/zh-Hans/guide/gateway/virtual-keys#schedule)。 |
| `Origin`    | `provider` 必填：可以接收该密钥的提供商源，例如 `https://api.openai.com`。请参阅[已批准的源](#secret-origin)。                                                              |
| `Backend`   | `vault`、`infisical`、`aws`、`google` 或 `azure`。                                                                                                                          |
| `Secret`    | 机密在存储中的名称或路径。                                                                                                                                                  |
| `TokenEnv`  | 存放密钥存储访问令牌的环境变量名称。仅在使用 `aws` 时为可选项，此时令牌为会话令牌。                                                                                         |

| 后端        | 其他字段                                                                                        |
| ----------- | ----------------------------------------------------------------------------------------------- |
| `vault`     | `Endpoint`（HTTPS 源）、KV 第 2 版引擎的 `Mount` 和 `Field`。写入操作会替换该路径下的全部内容。 |
| `infisical` | `Endpoint`（HTTPS 源）、`Project`、`Environment`，以及可选的 `Path`，其值以 `/` 开头。          |
| `aws`       | `Region`，以及变量名 `AccessKeyEnv` 和 `SecretKeyEnv`。                                         |
| `google`    | `Project`。                                                                                     |
| `azure`     | `Vault`，即 Key Vault 的名称。                                                                  |

- 网关直接使用所提供的令牌，不会续期。如果令牌有效期较短，必须由其他进程提供新令牌并重启网关。
- 为 `provider` 使用仅有读取权限的身份，为 `delivery` 使用另一个仅有写入权限的身份。
- 只要有一个条目不正确，所有条目都将无法使用。服务器仍会启动，但每次使用引用都会失败。

### 已批准的源 {#secret-origin}

`provider` 条目指定一个可以接收其密钥的提供商源。将 `Origin` 设置为提供商基础 URL 的协议、主机和端口（如有），不包含路径。对于基础 URL `https://api.openai.com/v1`，源为 `https://api.openai.com`。仅当基础 URL 写明端口时才填写端口。纯 HTTP 仅适用于 `localhost` 或回环地址。

只能将该引用用于此源上的提供商。网关会在保存密钥时检查源，并在读取密钥存储之前再次检查。`delivery` 条目不使用 `Origin`。

如果从没有 `Origin` 的版本升级，请为每个 `provider` 条目添加该字段并重启网关。在此之前，网关不会读取该机密。无需重新保存机密。

## Webhook 目标 {#webhooks}

`WEBHOOKS` 用于注册[告警](/zh-Hans/guide/gateway/monitoring#alerts)和[智能体运行](/zh-Hans/guide/gateway/agent-runs)停止通知的目标。

```json
[
  {
    "Workspace": "<workspace-id>",
    "Name": "ops",
    "URL": "https://hooks.example.org/gateway",
    "Secret": "<at-least-32-characters>"
  }
]
```

- `URL` 必须使用 HTTPS。`Name` 在工作区内唯一。
- `Secret` 用于对事件进行签名，长度至少为 32 字节。使用 `openssl rand -hex 32` 生成。
- 此变量包含机密，因此请通过密钥管理器提供。

值不正确不会导致服务器停止。错误会在您保存使用该目标的告警规则时显示。

## 设置错误

如果设置不正确，`serve` 会退出并显示 `gateway failed. Check the installation settings, database and listener`。该消息不会指出具体是哪项设置。[故障排查](/zh-Hans/guide/gateway/troubleshooting#start)介绍了如何找出该设置。
