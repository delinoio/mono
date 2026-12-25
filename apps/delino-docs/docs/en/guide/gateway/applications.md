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

The methods under `client.beta` do not work. They add the query parameter `beta=true`, and the gateway refuses it with status 400. The gateway forwards the `Anthropic-Version` and `Anthropic-Beta` headers.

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
