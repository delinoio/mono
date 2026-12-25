# Connect an application

An application needs three values: the address of the gateway, a virtual key and the name of an alias. Most SDKs need no other change.

## Values for each SDK {#values}

| SDK                       | Base URL                         | Key                    | Model             |
| ------------------------- | -------------------------------- | ---------------------- | ----------------- |
| OpenAI and compatible SDK | `https://gateway.example.org/v1` | Virtual key as API key | Name of the alias |
| Anthropic                 | `https://gateway.example.org`    | Virtual key as API key | Name of the alias |
| Google Gen AI             | `https://gateway.example.org`    | Virtual key as API key | Name of the alias |

The format of the request must be the native format of the provider behind the alias. The gateway does not convert formats. For the Anthropic SDK, use an alias with routes to a provider that permits `/v1/messages`. For the Google SDK, use an alias with routes to a provider that permits the Gemini operations.

Keep the virtual key in your secret manager, and supply it as an environment variable. Do not put it in the code of a browser or mobile application.

## OpenAI SDK

Python:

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

TypeScript:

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

The OpenAI SDKs also read the environment variables `OPENAI_BASE_URL` and `OPENAI_API_KEY`. The console shows these values on the **Overview** page.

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

The methods under `client.beta` work for messages and for the count of tokens. The gateway forwards their query parameter `beta=true`, and the `Anthropic-Version` and `Anthropic-Beta` headers. Version 0.3.0 and earlier versions refuse `beta=true` with status 400.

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

## Connect a coding agent {#coding-agents}

`delino-gateway setup` configures Claude Code, Codex or OpenCode 2 for one alias. It works on Linux and macOS, and needs a version after 0.3.0. The releases contain only Linux executables, so [build the command from the source](/guide/gateway/installation#build) on macOS.

1. Prepare the alias. Its provider must permit the operation of the client, and its routes need the features `streaming`, `tools` and `reasoning`:

   | Client      | Argument      | Operation              | Changed file                        |
   | ----------- | ------------- | ---------------------- | ----------------------------------- |
   | Claude Code | `claude-code` | `/v1/messages`         | `~/.claude/settings.json`           |
   | Codex       | `codex`       | `/v1/responses`        | `~/.codex/config.toml`              |
   | OpenCode 2  | `opencode`    | `/v1/chat/completions` | `~/.config/opencode/opencode.jsonc` |

2. [Save a login](/guide/gateway/cli#saved-login). Then look at the changes, and apply them:

   ```bash
   delino-gateway setup claude-code --model coding --issue-key --dry-run
   delino-gateway setup claude-code --model coding --issue-key
   ```

3. Restart the running sessions of the client.

The command changes only the settings of your user, and keeps your other settings and a backup. `--issue-key` issues a virtual key with the name of the client and the computer, and writes it to a private file that only you can read. To use a key that you already have, set `DELINO_GATEWAY_KEY`, or pipe the key to the command.

| Option               | Meaning                                                                                                                                 |
| -------------------- | --------------------------------------------------------------------------------------------------------------------------------------- |
| `--model <alias>`    | Alias for all work of the client, including background work.                                                                            |
| `--context <tokens>` | Context size of the alias. Without it, the client uses its own value for an unknown model. Claude Code uses one million tokens.         |
| `--issue-key`        | Issue a virtual key with your login. If you repeat the command, it keeps the issued key. This needs the `manage` and `use` permissions. |
| `--cloud`            | Use [Gateway Cloud](/guide/gateway/cloud) and its login.                                                                                |
| `--url <url>`        | Address of the gateway. With `--issue-key`, the default is the server of your saved login.                                              |
| `--dry-run`          | Show the changes. The command writes no file and issues no key.                                                                         |
| `--undo`             | Restore the previous settings. A setting that you changed afterward stays.                                                              |

To go back:

```bash
delino-gateway setup claude-code --undo
```

- The virtual key still works after `--undo`. The command shows its ID, so that you can [revoke it](/guide/gateway/virtual-keys).
- Long answers need a higher [time limit](/guide/gateway/inference-api#limits). Set `TimeoutSeconds` in the workspace and in each route, for example to `1800`.
- Claude Code uses adaptive thinking. Select a model that supports it.
- Do not turn on the model discovery of a client, because `GET /v1/models` does not list the aliases. Codex asks for this list by itself, and continues when the gateway refuses the request.
- The command does not change a configuration directory in a Git repository. If a variable in your terminal has priority over the settings, for example `ANTHROPIC_AUTH_TOKEN`, the output names it.

To let the agent also manage the gateway, see [Operate with an AI agent](/guide/gateway/ai-agents).

## Streaming

Use the streaming function of the SDK. Two conditions apply:

- The provider must permit the operation.
- The route must have the `streaming` [feature](/guide/gateway/routing#route-fields). Without it, the request gets status 422 with the code `no_eligible_route`.

The same rule applies to `tools`, `structured_outputs`, `images` and `reasoning`.

If the connection breaks during a stream, the gateway does not continue it, and does not send the request to another provider.

## Retries {#retries}

Many SDKs send a failed request again. The gateway already tries the other routes, so more retries can multiply the load and the cost. Turn off the automatic retries of the SDK, as in the examples, and decide with the response:

- Read `X-Delino-Gateway-Retryable`. If it is `true`, you can send the request again. If the response has a `Retry-After` header, wait for this time.
- If the value is `false`, do not send the request again. For the code `uncertain`, the provider possibly did the work.

If you must be sure that a request runs only once, send an [`Idempotency-Key`](/guide/gateway/inference-api#idempotency).

## Keep the request ID

Each response has an `X-Request-ID` header. Write it to the log of your application. It identifies the request in **Requests** in the console, and in `request.get`.

```python
raw = client.chat.completions.with_raw_response.create(
    model="coding",
    messages=[{"role": "user", "content": "Hello"}],
)
print(raw.headers["x-request-id"], raw.parse().choices[0].message.content)
```

## Add cost labels {#labels}

Send a JSON object of text values in `X-Delino-Gateway-Tags`. You can then [group the cost](/guide/gateway/usage#group) by each label.

```python
response = client.chat.completions.create(
    model="coding",
    messages=[{"role": "user", "content": "Hello"}],
    extra_headers={"X-Delino-Gateway-Tags": '{"project":"search","env":"production"}'},
)
```

The gateway stores the labels with the usage. Do not put personal data or secrets in them.

## Compare models in the Playground {#playground}

The Playground sends one input to a maximum of 16 aliases, and shows the answers, the latency, the tokens and the cost.

1. Open **Requests**, and then the **Playground** tab.
2. Paste the token of a virtual key. Enter the aliases and the input.
3. Select **I authorize these calls and charges**, and then **Compare models**.

**Warning:** The Playground sends real requests. The provider charges for them.

## Next steps

- [Inference API](/guide/gateway/inference-api) lists the operations, headers and error codes.
- [Troubleshooting](/guide/gateway/troubleshooting) helps with refused requests.
