# 连接应用程序

应用程序需要三个值：网关地址、虚拟密钥和别名。大多数 SDK 无需其他更改。

## 各 SDK 的配置值 {#values}

| SDK                 | 基础 URL                         | 密钥                    | 模型 |
| ------------------- | -------------------------------- | ----------------------- | ---- |
| OpenAI 及兼容的 SDK | `https://gateway.example.org/v1` | 将虚拟密钥用作 API 密钥 | 别名 |
| Anthropic           | `https://gateway.example.org`    | 将虚拟密钥用作 API 密钥 | 别名 |
| Google Gen AI       | `https://gateway.example.org`    | 将虚拟密钥用作 API 密钥 | 别名 |

请求必须采用别名背后提供商的原生格式。网关不会转换格式。对于 Anthropic SDK，请使用路由指向允许 `/v1/messages` 的提供商的别名。对于 Google SDK，请使用路由指向允许 Gemini 操作的提供商的别名。

请将虚拟密钥保存在密钥管理器中，并通过环境变量提供。不要将其写入浏览器或移动应用程序的代码中。

## OpenAI SDK

Python：

```python
import os

from openai import OpenAI

client = OpenAI(
    base_url="https://gateway.example.org/v1",
    api_key=os.environ["GATEWAY_KEY"],
    max_retries=0,
)
response = client.chat.completions.create(
    model="coding",
    messages=[{"role": "user", "content": "Hello"}],
)
print(response.choices[0].message.content)
```

TypeScript：

```ts
import OpenAI from "openai";

const client = new OpenAI({
  baseURL: "https://gateway.example.org/v1",
  apiKey: process.env.GATEWAY_KEY,
  maxRetries: 0,
});
const response = await client.chat.completions.create({
  model: "coding",
  messages: [{ role: "user", content: "Hello" }],
});
console.log(response.choices[0].message.content);
```

OpenAI SDK 还会读取环境变量 `OPENAI_BASE_URL` 和 `OPENAI_API_KEY`。控制台的**概览**页面会显示这些值。

## Anthropic SDK

```python
import os

import anthropic

client = anthropic.Anthropic(
    base_url="https://gateway.example.org",
    api_key=os.environ["GATEWAY_KEY"],
    max_retries=0,
)
message = client.messages.create(
    model="writer",
    max_tokens=256,
    messages=[{"role": "user", "content": "Hello"}],
)
print(message.content[0].text)
```

`client.beta` 下的方法可用于消息和 Token 计数。网关会转发这些方法的查询参数 `beta=true`，以及 `Anthropic-Version` 和 `Anthropic-Beta` 请求头。0.3.0 及更早版本会拒绝 `beta=true` 并返回状态码 400。

## Google Gen AI SDK

```python
import os

from google import genai

client = genai.Client(
    api_key=os.environ["GATEWAY_KEY"],
    http_options={"base_url": "https://gateway.example.org"},
)
response = client.models.generate_content(model="gemini", contents="Hello")
print(response.text)
```

## 连接编程智能体 {#coding-agents}

`delino-gateway setup` 可将 Claude Code、Codex 或 OpenCode 2 配置为使用某个别名。它适用于 Linux 和 macOS，需要高于 0.3.0 的版本。发行版只包含 Linux 可执行文件，因此在 macOS 上请[从源代码构建该命令](/zh-Hans/guide/gateway/installation#build)。

1. 准备别名。其提供商必须允许客户端所用的操作，且其路由需要具有 `streaming`、`tools` 和 `reasoning` 功能：

   | 客户端      | 参数          | 操作                   | 更改的文件                          |
   | ----------- | ------------- | ---------------------- | ----------------------------------- |
   | Claude Code | `claude-code` | `/v1/messages`         | `~/.claude/settings.json`           |
   | Codex       | `codex`       | `/v1/responses`        | `~/.codex/config.toml`              |
   | OpenCode 2  | `opencode`    | `/v1/chat/completions` | `~/.config/opencode/opencode.jsonc` |

2. [保存登录信息](/zh-Hans/guide/gateway/cli#saved-login)。然后查看更改并应用：

   ```bash
   delino-gateway setup claude-code --model coding --issue-key --dry-run
   delino-gateway setup claude-code --model coding --issue-key
   ```

3. 重启客户端正在运行的会话。

该命令只更改您的用户设置，并保留其他设置和一份备份。`--issue-key` 会签发一个以客户端和计算机命名的虚拟密钥，并将其写入只有您能读取的私有文件。要使用已有的密钥，请设置 `DELINO_GATEWAY_KEY`，或通过管道将密钥传给该命令。

| 选项                 | 含义                                                                                                                                                                                                                                                                                                                              |
| -------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `--model <alias>`    | 客户端所有工作（包括后台工作）使用的别名。                                                                                                                                                                                                                                                                                        |
| `--context <tokens>` | 别名的上下文大小。如果不指定，客户端会按未知模型使用自己的默认值。Claude Code 使用一百万 Token。                                                                                                                                                                                                                                  |
| `--issue-key`        | 使用您的登录信息签发虚拟密钥。如果重复执行该命令，则保留已签发的密钥。在高于 0.7.4 的版本中，命令拒绝将该密钥用于其他工作区：请运行 `--undo`，吊销旧密钥，然后重新设置。在 0.9.0 及更高版本中，对于未记录工作区的密钥（例如由 0.7.4 或更早版本签发的密钥），命令同样拒绝重复使用。请按相同步骤操作。需要 `manage` 和 `use` 权限。 |
| `--cloud`            | 使用 [Gateway Cloud](/zh-Hans/guide/gateway/cloud) 及其登录信息。                                                                                                                                                                                                                                                                 |
| `--url <url>`        | 网关的地址。使用 `--issue-key` 时，默认值为已保存登录信息中的服务器。                                                                                                                                                                                                                                                             |
| `--dry-run`          | 显示更改。命令不会写入文件，也不会签发密钥。                                                                                                                                                                                                                                                                                      |
| `--undo`             | 恢复以前的设置。您之后自行更改的设置会保留。                                                                                                                                                                                                                                                                                      |

要恢复原状：

```bash
delino-gateway setup claude-code --undo
```

- 执行 `--undo` 后，虚拟密钥仍然有效。命令会显示其 ID，方便您[吊销该密钥](/zh-Hans/guide/gateway/virtual-keys)。
- 较长的回答需要更长的[时间限制](/zh-Hans/guide/gateway/inference-api#limits)。请在工作区和每条路由中设置 `TimeoutSeconds`，例如 `1800`。
- Claude Code 使用自适应思考（adaptive thinking）。请选择支持该功能的模型。
- 请勿开启客户端的模型发现功能，因为 `GET /v1/models` 不会列出别名。Codex 会自行请求该列表，网关拒绝后它仍会继续工作。
- 该命令不会更改位于 Git 仓库中的配置目录。如果终端中的某个变量（例如 `ANTHROPIC_AUTH_TOKEN`）优先于这些设置，输出中会显示其名称。

如果还想让智能体管理网关，请参阅[使用 AI 智能体运维](/zh-Hans/guide/gateway/ai-agents)。

## 流式传输

使用 SDK 的流式传输功能。必须满足两个条件：

- 提供商必须允许该操作。
- 路由必须具备 `streaming` [功能](/zh-Hans/guide/gateway/routing#route-fields)。否则，请求会收到状态码 422，错误代码为 `no_eligible_route`。

同样的规则也适用于 `tools`、`structured_outputs`、`images` 和 `reasoning`。

如果在流式传输期间连接中断，网关不会恢复传输，也不会将请求发送给其他提供商。

## 重试 {#retries}

许多 SDK 会重新发送失败的请求。网关已经会尝试其他路由，因此额外的重试可能会使负载和费用成倍增加。请按照示例关闭 SDK 的自动重试功能，并根据响应决定是否重试：

- 读取 `X-Delino-Gateway-Retryable`。如果值为 `true`，则可以重新发送请求。如果响应包含 `Retry-After` 响应头，请等待指定的时长。
- 如果值为 `false`，则不要重新发送请求。如果错误代码为 `uncertain`，提供商可能已经完成了处理。

如果必须确保请求只执行一次，请发送 [`Idempotency-Key`](/zh-Hans/guide/gateway/inference-api#idempotency)。

## 保留请求 ID

每个响应都包含 `X-Request-ID` 响应头。请将其写入应用程序日志。您可以通过它在控制台的**请求**页面和 `request.get` 中找到该请求。

```python
raw = client.chat.completions.with_raw_response.create(
    model="coding",
    messages=[{"role": "user", "content": "Hello"}],
)
print(raw.headers["x-request-id"], raw.parse().choices[0].message.content)
```

## 添加费用标签 {#labels}

在 `X-Delino-Gateway-Tags` 中发送一个值均为文本的 JSON 对象，之后就可以按每个标签[汇总费用](/zh-Hans/guide/gateway/usage#group)。

```python
response = client.chat.completions.create(
    model="coding",
    messages=[{"role": "user", "content": "Hello"}],
    extra_headers={"X-Delino-Gateway-Tags": '{"project":"search","env":"production"}'},
)
```

网关会将标签与用量数据一起存储。请勿在标签中包含个人数据或机密信息。

## 在 Playground 中比较模型 {#playground}

Playground 会将同一份输入发送给最多 16 个别名，并显示回答、延迟、Token 数和费用。

1. 打开**请求**，然后切换到 **Playground** 选项卡。
2. 粘贴虚拟密钥的令牌。输入别名和输入内容。
3. 勾选**我授权这些调用和费用**，然后选择**比较模型**。

**警告：** Playground 会发送真实请求。提供商会对这些请求收费。

## 后续步骤

- [推理 API](/zh-Hans/guide/gateway/inference-api) 列出了操作、请求头和响应头以及错误代码。
- [故障排查](/zh-Hans/guide/gateway/troubleshooting) 可帮助您排查请求被拒绝的问题。
