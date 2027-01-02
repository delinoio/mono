# 推理 API

网关在自己的地址上接受提供商的原生 HTTP API 请求。本页列出了操作、请求头和响应头、状态码及限制。

## 身份验证

请仅发送一个虚拟密钥，放在以下任一位置：

- `Authorization: Bearer <virtual-key>`
- `X-Api-Key: <virtual-key>`，适用于 Anthropic 客户端
- `X-Goog-Api-Key: <virtual-key>`，适用于 Gemini 客户端

携带两个不同凭据的请求会收到状态码 401。在高于 0.3.0 的版本中，可以在两个请求头中使用同一个密钥。网关也接受 Gemini 客户端的 `key` 查询参数。请勿使用该参数，因为代理可能会将 URL 写入日志。网关会在将请求发送给提供商之前移除该参数。

## 操作 {#operations}

提供商必须在其 `Operations` 中允许相应操作。请使用下表中的路径。默认情况下，真实提供商仅允许 `/v1/chat/completions`。

| 分组            | 方法和路径                                                                                                                    |
| --------------- | ----------------------------------------------------------------------------------------------------------------------------- |
| OpenAI 文本     | `POST /v1/chat/completions`、`POST /v1/responses`、`POST /v1/responses/input_tokens`、`POST /v1/embeddings`                   |
| 已存储的响应    | `GET /v1/responses/{id}`、`GET /v1/responses/{id}/input_items`、`DELETE /v1/responses/{id}`、`POST /v1/responses/{id}/cancel` |
| 模型            | `GET /v1/models`、`GET /v1/models/{id}`                                                                                       |
| Anthropic       | `POST /v1/messages`、`POST /v1/messages/count_tokens`                                                                         |
| Gemini          | `POST /v1/models/{model}:<method>` 和 `POST /v1beta/models/{model}:<method>`                                                  |
| 图像            | `POST /v1/images/generations`、`POST /v1/images/edits`                                                                        |
| 音频            | `POST /v1/audio/speech`、`POST /v1/audio/transcriptions`                                                                      |
| 实时            | 通过 `GET /v1/realtime?model=<alias>` 建立 WebSocket 连接                                                                     |
| 文件            | `POST /v1/files`、`GET /v1/files`、`GET /v1/files/{id}`、`GET /v1/files/{id}/content`、`DELETE /v1/files/{id}`                |
| 批处理          | `POST /v1/batches`、`GET /v1/batches`、`GET /v1/batches/{id}`、`POST /v1/batches/{id}/cancel`                                 |
| OpenRouter 视频 | `POST /api/v1/videos`、`GET /api/v1/videos/models`、`GET /api/v1/videos/{id}`、`GET /api/v1/videos/{id}/content`              |
| 其他            | `POST /v1/rerank`、`POST /v1/moderations`、`POST /v1/ocr`、`POST /v1/search`                                                  |

Gemini 方法包括 `generateContent`、`streamGenerateContent`、`countTokens`、`embedContent`、`batchEmbedContents` 和 `predict`。

网关按原生格式转发请求。请查阅提供商的文档，确认其支持相应操作。网关可识别每种格式的顶级字段。如果请求中存在未知字段、未知查询参数或重复字段，网关会拒绝请求并返回状态码 400，因此提供商刚推出的功能可能无法使用。对于 Anthropic 操作，网关接受查询参数 `beta=true`。对于 Gemini 操作，网关在 `alt` 和 `$alt` 查询参数中仅接受 `json`、`json;enum-encoding=int` 和 `sse`，并以 HTTP 400 `invalid_request` 拒绝 `proto`、`media` 及其他值。

## 服务层级 {#service-tiers}

在 `/v1/chat/completions`、`/v1/responses` 和 `/v1/messages` 中，您可以省略 `service_tier`，也可以将其设为 `null`。Chat Completions 和 Responses 还接受 `auto`、`default`、`flex` 和 `on_demand`。Messages 还接受 `auto` 和 `standard_only`。网关会原样转发接受的值。

网关无法针对服务层级应用单独的费率。对于 `fast` 和 `priority` 等其他值，网关会在请求到达提供商之前返回 HTTP 400 `invalid_request`。如果您的客户端发送其中任一值，请关闭快速模式。如果您让提供商选择服务层级，请确认提供商账户的默认层级与路由费率一致。

## 选择模型 {#model}

- 在 `model` 字段中发送别名。对于 Gemini，别名位于 URL 中：`/v1beta/models/<alias>:generateContent`。
- 如果工作区设置了 `DefaultAlias`，则以下路径无需指定模型即可使用：`/v1/chat/completions`、`/v1/responses`、`/v1/embeddings`、`/v1/messages` 和 `/v1/audio/speech`。如果没有默认别名，请求会收到状态码 400。
- 不指定模型的操作使用默认别名的路由。例如 `GET /v1/models`、文件操作和批处理操作。使用这些操作之前，请在[工作区配置](/zh-Hans/guide/gateway/configuration#settings)中设置 `DefaultAlias`。
- `GET /v1/models` 返回默认别名所对应的提供商的模型列表，不会列出别名。

如果 Gemini 请求体中再次指定模型，则其值必须为 `models/<alias>`。网关仅允许在 `embedContent`、`batchEmbedContents` 的各个条目以及 `countTokens` 的 `generateContentRequest` 中使用此字段。

## 请求头 {#request-headers}

| 请求头                      | 含义                                                                                         |
| --------------------------- | -------------------------------------------------------------------------------------------- |
| `Idempotency-Key`           | 确保一个逻辑请求仅执行一次。请参阅[幂等性](#idempotency)。                                   |
| `X-Delino-Gateway-Session`  | 会话 ID。网关优先使用上次处理该[会话](/zh-Hans/guide/gateway/routing#sessions)的提供商密钥。 |
| `X-Delino-Gateway-Task`     | 用于[路由规则](/zh-Hans/guide/gateway/routing#rules)的任务名称。                             |
| `X-Delino-Gateway-Tags`     | 用于标记用量的 JSON 对象，包含文本标签，最大为 4096 字节。                                   |
| `X-Delino-Gateway-Customer` | 客户 ID。密钥策略必须设置 [`TrustedCustomer`](/zh-Hans/guide/gateway/policies#customers)。   |
| `X-Delino-Gateway-Priority` | [队列](/zh-Hans/guide/gateway/policies#queue)的优先级类别。                                  |
| `X-Delino-Gateway-Run`      | [运行 ID](/zh-Hans/guide/gateway/agent-runs)。                                               |

网关仅向提供商发送 `Accept`、`Range`、`Content-Type`、`Anthropic-Version`、`Anthropic-Beta` 和 `OpenAI-Beta`，以及网关自己的凭据。网关会移除 Cookie 和所有其他请求头。有两个[提供商字段](/zh-Hans/guide/gateway/providers#fields)例外：`SessionHeader` 会发送会话的化名标识符，`ForwardUserAgent` 会发送客户端的 `User-Agent`。

## 响应头

| 响应头                       | 含义                                                            |
| ---------------------------- | --------------------------------------------------------------- |
| `X-Request-ID`               | 请求在网关中的 ID。                                             |
| `X-Delino-Gateway-Code`      | 错误代码。仅在错误来自网关时返回。                              |
| `X-Delino-Gateway-Retryable` | 如果稍后重试同一请求可能成功且没有重复执行的风险，则为 `true`。 |
| `X-Delino-Gateway-Cache`     | 如果响应来自结果缓存，则为 `hit`。                              |
| `Retry-After`                | 距第一条路由恢复可用的秒数，或提供商指定的等待时间。            |

网关不会转发提供商的其他响应头。

## 错误 {#errors}

错误响应体的格式与所调用的 API 一致。对于 OpenAI 路径，`error.code` 为网关错误代码。对于其他格式，请读取 `X-Delino-Gateway-Code`。网关不会转发提供商的错误文本，因为其中可能包含请求的部分内容。

```json
{
  "error": {
    "code": "no_eligible_route",
    "message": "Unprocessable Entity",
    "param": null,
    "type": "no_eligible_route"
  }
}
```

| 状态码       | 错误代码                      | 可重试     | 原因                                                                                                                                                                            |
| ------------ | ----------------------------- | ---------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 400          | `invalid_request`             | 否         | 路径、字段或查询参数未知，JSON 无效，或者未指定模型且没有默认别名。                                                                                                             |
| 401          | `authentication`              | 否         | 虚拟密钥缺失、未知、已过期或已吊销，或者指定的运行不正确或已停止。在 Gateway Cloud 中，密钥认证失败会返回 401 `invalid_api_key`，目录或结算查询失败则会返回 503 `unavailable`。 |
| 402          | `budget_exhausted`            | 否         | 预算已用尽，或已达到请求数或 Token 数上限。                                                                                                                                     |
| 403          | `permission_denied`           | 否         | 内容规则或工具规则拦截了请求，密钥所有者失去了访问权限，或者不允许使用该请求头。                                                                                                |
| 403          | `policy_denied`               | 否         | 内容规则或工具规则拦截了响应。                                                                                                                                                  |
| 404          | `resource_unavailable`        | 否         | 文件、批处理任务、视频或响应未知、已过期或属于其他密钥。                                                                                                                        |
| 409          | `idempotency_conflict`        | 否         | `Idempotency-Key` 已用于其他请求。                                                                                                                                              |
| 409          | `unavailable`、`uncertain`    | 否         | 使用此 `Idempotency-Key` 的请求已结束，但其结果不可用。                                                                                                                         |
| 413          | `payload_too_large`           | 否         | 请求体超过 64 MiB。                                                                                                                                                             |
| 422          | `no_eligible_route`           | 否         | 没有可处理该请求的路由。请[模拟请求](/zh-Hans/guide/gateway/routing#simulate)以查看原因。                                                                                       |
| 429          | `rate_limit`                  | 是         | 已达到网关或提供商的每分钟请求数或 Token 数限制，或者所有路由都因限制或[不健康的模型](/zh-Hans/guide/gateway/routing#health)而等待。                                            |
| 429          | `capacity`                    | 是         | 所有并发槽位均已占用。                                                                                                                                                          |
| 429          | `queue_full`、`queue_expired` | 是         | 队列已满，或请求等待时间过长。                                                                                                                                                  |
| 499          | `cancelled`                   | 否         | 有人停止了运行，或客户端断开了连接。                                                                                                                                            |
| 502          | `uncertain`                   | 否         | 与提供商的连接中断。提供商可能已经完成了处理。                                                                                                                                  |
| 503          | `price_unknown`               | 否         | 路由未设置价格。                                                                                                                                                                |
| 503          | `dispatch_unavailable`        | 视情况而定 | 请求期间配置发生变化，或无法读取提供商密钥。                                                                                                                                    |
| 503          | `settlement_pending`          | 否         | 提供商已响应，但网关无法记录费用。                                                                                                                                              |
| 503          | `verification_failed`         | 是         | 网关无法使用其数据库，或网关正在关闭。                                                                                                                                          |
| 504          | `timeout`                     | 视情况而定 | 已超时。仅当请求未到达提供商时才可重试。                                                                                                                                        |
| 提供商状态码 | `credential_exhausted`        | 视情况而定 | 提供商处的账号没有余额、配额或订阅。                                                                                                                                            |
| 提供商状态码 | `upstream_failure`            | 视情况而定 | 提供商拒绝了请求，或网关无法连接到提供商。状态码为 500 至 599 时可重试。                                                                                                        |

流式传输开始后，网关无法更改状态码。如果提供商此时发生故障，流式传输会在没有正常的最后一个事件的情况下结束。

## 幂等性 {#idempotency}

为每个逻辑请求发送唯一的 `Idempotency-Key`。这样，网关只会向提供商发送一次该请求。

| 使用相同密钥发送第二个请求时的情况 | 响应                                                                                                      |
| ---------------------------------- | --------------------------------------------------------------------------------------------------------- |
| 第一个请求仍在执行                 | 202，响应体为 `{"status":"pending","request_id":"<id>"}`                                                  |
| 第一个请求已结束                   | 409 `unavailable`。如果使用了[结果缓存](/zh-Hans/guide/gateway/configuration#cache)，则返回已存储的响应。 |
| 第一个请求创建了批处理任务或视频   | 批处理任务或视频的 ID。                                                                                   |
| 第一个请求的结果不确定             | 409 `uncertain`                                                                                           |
| 请求内容不同                       | 409 `idempotency_conflict`                                                                                |

除发生冲突的情况外，第二个响应的 `X-Request-ID` 为第一个请求的 ID。网关会在请求结束后保留该密钥 24 小时。对于结果不确定的请求，网关会一直保留该密钥，直到您[结算该请求](/zh-Hans/guide/gateway/usage#settle)。该密钥也适用于被提供商拒绝的调用，因此再次尝试时请使用新密钥。

## 文件、批处理任务、视频和已存储的响应 {#resources}

这些对象由提供商存储。网关会将提供商的 ID 替换为自己的 ID，并且仅接受来自同一虚拟密钥的这些 ID。

- 请使用网关返回的 ID，`previous_response_id` 和 `input_file_id` 等字段也应使用该 ID。
- 所有后续请求都会发送到同一个提供商账号。请确保该提供商密钥和路由始终可用。
- 网关无法恢复提供商已删除的对象。工作区配置中的 `ResourceSeconds` 可以缩短可访问时间。
- 列表仅显示属于该虚拟密钥的对象。即使页面为空，仍可能出现 `"has_more": true`。此时请使用该页的 `last_id` 继续查询。
- 指定提供商向量存储或容器的请求会被拒绝，并返回状态码 404。容器为 `{"type": "auto"}` 的 `code_interpreter` 工具可以使用。不支持 `conversation` 字段，包含该字段的请求会返回状态码 400。
- 在高于 0.6.4 的版本中，批处理输入文件的用途必须为 `batch`，并且每一行的 `body.model` 都必须指定同一个提供商模型 ID。其他文件会被拒绝，并返回状态码 400。虚拟密钥必须有权使用该模型，且该模型需要有 Token 价格。如果文件是使用早期版本上传的，请重新上传。
- 在高于 0.6.4 的版本中，批处理任务结束后，当您首次通过网关读取或列出它时，网关会记录其用量。网关不会在后台检查。在此之前，请求处于[未结算](/zh-Hans/guide/gateway/usage#settle)状态，并保留整个文件的预留额度。
- 在高于 0.7.4 的版本中，如果请求正文引用了提供商存储的对象（例如文件或之前的响应），批处理输入文件的上传也会被拒绝。错误信息会指出对应的输入行。
- 在高于 0.7.4 的版本中，非免费路由上的后台响应（`"background": true`）会保留其预留额度，直到您通过网关读取或取消它且提供商报告用量。网关不会自行检查。
- 网关无法取消 OpenRouter 上的视频任务。`video.cancel` 只会记录您的请求，提供商仍可能收费。

## 限制 {#limits}

| 项目                             | 限制                                                                                    |
| -------------------------------- | --------------------------------------------------------------------------------------- |
| 请求体                           | 64 MiB                                                                                  |
| 非流式响应体                     | 64 MiB                                                                                  |
| 单个服务器发送事件               | 8 MiB                                                                                   |
| 单条 Realtime 消息               | 16 MiB                                                                                  |
| 接收请求的时间                   | 2 分钟                                                                                  |
| 单个请求的总耗时（包括所有尝试） | 120 秒。可通过 [`TimeoutSeconds`](/zh-Hans/guide/gateway/configuration#settings) 修改。 |
| 压缩请求体（`Content-Encoding`） | 不支持                                                                                  |

流式传输和 Realtime 会话也会在达到时间限制时结束。对于耗时较长的智能体响应，请同时增大工作区**和**该别名的每条路由中的 `TimeoutSeconds` 值。如果路由未单独设置该值，即使工作区允许更长时间，该路由上的每次尝试也会在 120 秒后结束。

## 实时

向 `/v1/realtime?model=<alias>` 建立 WebSocket 连接。也支持使用 `openai-insecure-api-key.<virtual-key>` 子协议的浏览器客户端。路由需要支持 `streaming` 功能并使用真实提供商。网关不会将会话转移到其他提供商。

## 后续步骤

- [连接应用程序](/zh-Hans/guide/gateway/applications)提供了 SDK 示例。
- [故障排查](/zh-Hans/guide/gateway/troubleshooting)列出了问题原因和解决方法。
