# Inference API

The gateway accepts the native HTTP APIs of the providers on its own address. This page lists the operations, the headers, the status codes and the limits.

## Authentication

Send exactly one virtual key, in one of these places:

- `Authorization: Bearer <virtual-key>`
- `X-Api-Key: <virtual-key>`, for Anthropic clients
- `X-Goog-Api-Key: <virtual-key>`, for Gemini clients

A request with two different credentials gets status 401. The same key in two headers works in versions after 0.3.0. The gateway also accepts the `key` query parameter of Gemini clients. Do not use it, because proxies can write URLs to their logs. It is removed before the request goes to the provider.

## Operations {#operations}

A provider must permit an operation in its `Operations`. Use the paths from this table. By default, a real provider permits only `/v1/chat/completions`.

| Group            | Method and path                                                                                                               |
| ---------------- | ----------------------------------------------------------------------------------------------------------------------------- |
| OpenAI text      | `POST /v1/chat/completions`, `POST /v1/responses`, `POST /v1/responses/input_tokens`, `POST /v1/embeddings`                   |
| Stored responses | `GET /v1/responses/{id}`, `GET /v1/responses/{id}/input_items`, `DELETE /v1/responses/{id}`, `POST /v1/responses/{id}/cancel` |
| Models           | `GET /v1/models`, `GET /v1/models/{id}`                                                                                       |
| Anthropic        | `POST /v1/messages`, `POST /v1/messages/count_tokens`                                                                         |
| Gemini           | `POST /v1/models/{model}:<method>` and `POST /v1beta/models/{model}:<method>`                                                 |
| Images           | `POST /v1/images/generations`, `POST /v1/images/edits`                                                                        |
| Audio            | `POST /v1/audio/speech`, `POST /v1/audio/transcriptions`                                                                      |
| Realtime         | WebSocket on `GET /v1/realtime?model=<alias>`                                                                                 |
| Files            | `POST /v1/files`, `GET /v1/files`, `GET /v1/files/{id}`, `GET /v1/files/{id}/content`, `DELETE /v1/files/{id}`                |
| Batches          | `POST /v1/batches`, `GET /v1/batches`, `GET /v1/batches/{id}`, `POST /v1/batches/{id}/cancel`                                 |
| OpenRouter video | `POST /api/v1/videos`, `GET /api/v1/videos/models`, `GET /api/v1/videos/{id}`, `GET /api/v1/videos/{id}/content`              |
| Other            | `POST /v1/rerank`, `POST /v1/moderations`, `POST /v1/ocr`, `POST /v1/search`                                                  |

The Gemini methods are `generateContent`, `streamGenerateContent`, `countTokens`, `embedContent`, `batchEmbedContents` and `predict`.

The gateway forwards the request in its native format. Check with the documentation of the provider that it supports the operation. The gateway knows the top-level fields of each format. It refuses an unknown field, an unknown query parameter and a duplicate field with status 400, so a very new provider feature may not work. For the Anthropic operations, it accepts the query parameter `beta=true`.

## Select the model {#model}

- Send the alias in the `model` field. For Gemini, the alias is in the URL: `/v1beta/models/<alias>:generateContent`.
- If the workspace has a `DefaultAlias`, these paths work without a model: `/v1/chat/completions`, `/v1/responses`, `/v1/embeddings`, `/v1/messages` and `/v1/audio/speech`. Without a default alias, the request gets status 400.
- Operations that name no model use the routes of the default alias. Examples are `GET /v1/models`, files and batches. Set a `DefaultAlias` in the [workspace configuration](/guide/gateway/configuration#settings) before you use them.
- `GET /v1/models` returns the model list of the provider behind the default alias. It does not list the aliases.

If a Gemini body repeats the model, it must be `models/<alias>`. The gateway permits this field only in `embedContent`, in the items of `batchEmbedContents` and in the `generateContentRequest` of `countTokens`.

## Request headers {#request-headers}

| Header                      | Meaning                                                                                                           |
| --------------------------- | ----------------------------------------------------------------------------------------------------------------- |
| `Idempotency-Key`           | Runs a logical request only once. See [Idempotency](#idempotency).                                                |
| `X-Delino-Gateway-Session`  | Session ID. The gateway prefers the provider key that served the [session](/guide/gateway/routing#sessions) last. |
| `X-Delino-Gateway-Task`     | Task name for [routing rules](/guide/gateway/routing#rules).                                                      |
| `X-Delino-Gateway-Tags`     | JSON object of text labels for the usage, up to 4096 bytes.                                                       |
| `X-Delino-Gateway-Customer` | Customer ID. The key policy must have [`TrustedCustomer`](/guide/gateway/policies#customers).                     |
| `X-Delino-Gateway-Priority` | Priority class for the [queue](/guide/gateway/policies#queue).                                                    |
| `X-Delino-Gateway-Run`      | [Run ID](/guide/gateway/agent-runs).                                                                              |

To the provider, the gateway sends only `Accept`, `Range`, `Content-Type`, `Anthropic-Version`, `Anthropic-Beta` and `OpenAI-Beta`, and its own credential. It removes cookies and all other headers. Two [provider fields](/guide/gateway/providers#fields) make an exception: `SessionHeader` sends a pseudonym of the session, and `ForwardUserAgent` sends the `User-Agent` of the client.

## Response headers

| Header                       | Meaning                                                                                  |
| ---------------------------- | ---------------------------------------------------------------------------------------- |
| `X-Request-ID`               | ID of the request in the gateway.                                                        |
| `X-Delino-Gateway-Code`      | Error code. Only on an error from the gateway.                                           |
| `X-Delino-Gateway-Retryable` | `true` if the same request can succeed later without a risk of double work.              |
| `X-Delino-Gateway-Cache`     | `hit` if the response comes from the result cache.                                       |
| `Retry-After`                | Seconds until the first route is available again, or the waiting time from the provider. |

The other headers of the provider are not forwarded.

## Errors {#errors}

The body of an error has the format of the API that you called. For OpenAI paths, `error.code` is the gateway code. For the other formats, read `X-Delino-Gateway-Code`. The gateway does not forward the error text of the provider, because it can contain parts of the request.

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

| Status          | Code                          | Retryable | Cause                                                                                                  |
| --------------- | ----------------------------- | --------- | ------------------------------------------------------------------------------------------------------ |
| 400             | `invalid_request`             | No        | Unknown path, field or query parameter, invalid JSON, or no model and no default alias.                |
| 401             | `authentication`              | No        | Virtual key missing, unknown, expired or revoked, or a wrong or stopped run.                           |
| 402             | `budget_exhausted`            | No        | A budget, a request cap or a token cap is used up.                                                     |
| 403             | `permission_denied`           | No        | A content or tool rule blocked the request, the key owner lost access, or the header is not permitted. |
| 403             | `policy_denied`               | No        | A content or tool rule blocked the response.                                                           |
| 404             | `resource_unavailable`        | No        | Unknown or expired file, batch, video or response, or it belongs to another key.                       |
| 409             | `idempotency_conflict`        | No        | The `Idempotency-Key` was used for a different request.                                                |
| 409             | `unavailable`, `uncertain`    | No        | A request with this `Idempotency-Key` ended, and its result is not available.                          |
| 413             | `payload_too_large`           | No        | The request body is larger than 64 MiB.                                                                |
| 422             | `no_eligible_route`           | No        | No route can serve the request. [Simulate it](/guide/gateway/routing#simulate) to see the reason.      |
| 429             | `rate_limit`                  | Yes       | A limit of requests or tokens per minute, of the gateway or of the provider.                           |
| 429             | `capacity`                    | Yes       | All concurrency slots are in use.                                                                      |
| 429             | `queue_full`, `queue_expired` | Yes       | The queue is full, or the request waited too long.                                                     |
| 499             | `cancelled`                   | No        | Somebody stopped the run, or the client disconnected.                                                  |
| 502             | `uncertain`                   | No        | The connection to the provider broke. The provider possibly did the work.                              |
| 503             | `price_unknown`               | No        | The route has no price.                                                                                |
| 503             | `dispatch_unavailable`        | Varies    | The configuration changed during the request, or the provider key could not be read.                   |
| 503             | `settlement_pending`          | No        | The provider answered, but the gateway could not record the cost.                                      |
| 503             | `verification_failed`         | Yes       | The gateway cannot use its database, or it is shutting down.                                           |
| 504             | `timeout`                     | Varies    | A time limit ended. It is retryable only if the request did not reach the provider.                    |
| Provider status | `credential_exhausted`        | Varies    | The account at the provider has no balance, quota or subscription.                                     |
| Provider status | `upstream_failure`            | Varies    | The provider refused the request. It is retryable for a status from 500 to 599.                        |

After a stream starts, the gateway cannot change the status. If the provider fails then, the stream ends without its normal last event.

## Idempotency {#idempotency}

Send a unique `Idempotency-Key` for each logical request. The gateway then sends the request to a provider only once.

| Second request with the same key           | Response                                                                                             |
| ------------------------------------------ | ---------------------------------------------------------------------------------------------------- |
| The first request is active                | 202 with `{"status":"pending","request_id":"<id>"}`                                                  |
| The first request ended                    | 409 `unavailable`. With the [result cache](/guide/gateway/configuration#cache), the stored response. |
| The first request created a batch or video | The ID of the batch or video.                                                                        |
| The first outcome is uncertain             | 409 `uncertain`                                                                                      |
| The request is different                   | 409 `idempotency_conflict`                                                                           |

The `X-Request-ID` of the second response is the ID of the first request, except for a conflict. The gateway keeps the key for 24 hours after the end of the request. An uncertain request keeps it until you [settle the request](/guide/gateway/usage#settle). The key also applies to refused provider calls, so use a new key for a new attempt.

## Files, batches, videos and stored responses {#resources}

The provider stores these objects. The gateway replaces the provider IDs with its own IDs, and accepts them only from the same virtual key.

- Use the ID that the gateway returned, also in fields such as `previous_response_id` and `input_file_id`.
- All later requests go to the same provider account. Keep this provider key and route available.
- The gateway cannot recover an object that the provider deleted. `ResourceSeconds` in the workspace configuration can shorten the access time.
- A list shows only the objects of the virtual key. An empty page can still have `"has_more": true`. Then continue with its `last_id`.
- Requests with vector stores, conversations or containers of the provider are refused with status 404.
- The gateway cannot cancel a video at OpenRouter. `video.cancel` only records your request, and the provider can still charge.

## Limits {#limits}

| Item                                           | Limit                                                                                  |
| ---------------------------------------------- | -------------------------------------------------------------------------------------- |
| Request body                                   | 64 MiB                                                                                 |
| Response body without streaming                | 64 MiB                                                                                 |
| One server-sent event                          | 8 MiB                                                                                  |
| One Realtime message                           | 16 MiB                                                                                 |
| Time to receive the request                    | 2 minutes                                                                              |
| Time for one request, with all attempts        | 120 seconds. Change it with [`TimeoutSeconds`](/guide/gateway/configuration#settings). |
| Compressed request bodies (`Content-Encoding`) | Not supported                                                                          |

A stream and a Realtime session also end at the time limit. For long agent responses, increase `TimeoutSeconds` in the workspace **and** in each route of the alias. Each attempt on a route without its own value ends after 120 seconds, also if the workspace permits more time.

## Realtime

Open a WebSocket to `/v1/realtime?model=<alias>`. Browser clients that use the subprotocol `openai-insecure-api-key.<virtual-key>` also work. The route needs the `streaming` feature and a real provider. The gateway does not move a session to another provider.

## Next steps

- [Connect an application](/guide/gateway/applications) shows SDK examples.
- [Troubleshooting](/guide/gateway/troubleshooting) lists causes and fixes.
