# Delino Gateway server

## Scope

The gateway lives in `oss-servers/gateway/`.

## Runtime and Language

Go, with PostgreSQL for shared durable state.

## Users and Operators

Operators, authorized workspaces and SDK clients.

## Interfaces and Contracts

Enforce workspace and logical key membership before admission. Reject a request without a valid credential before it takes the installation state write lock. Check the credential again under that lock before the gateway reserves capacity or changes state. A request reserves all applicable windows before dispatch. Hold concurrency through stream completion. Recheck grants at dispatch and on every fallback. Treat ambiguous attempts as unresolved and never replay after commitment. Keep original paths and native envelopes for OpenAI, Anthropic, Gemini, media and specialist APIs. Use an outbound Connect connection for Hybrid. Reject expired policy and report only status and aggregate usage.

Fall back in the same request after a definite provider refusal or outage: 401, 402, 403, 429, 5xx or a failed connection. Never retry 400, 404, 422 or another 4xx, an uncertain outcome or a committed response. After 401, 402, 403 or a 429 with verified evidence of exhaustion or of a model outside the plan, never send the request to the same credential again. Settle and record each attempt. Keep resource and account bindings, grants, reservations and Mock isolation on every fallback.

Provider and credential `RPM` and `TPM` limits count every attempt whose dispatch started, for the one-minute rate window. A fallback keeps the sample and the estimated tokens of such an attempt on its provider and credential, also after a failed connection. Workspace, customer and key rate limits count a request once. A fallback releases every other hold of the earlier attempt, and every hold of an attempt whose dispatch did not start.

With the queue enabled, a fallback takes capacity that it does not already hold in the queue order of an admission. Waiting requests of a higher or the same priority go first. A fallback does not wait in the queue. It skips a route whose capacity belongs to a waiting request.

A native event stream is complete only after the terminal signal of its path: `[DONE]` for chat completions, `message_stop` for Messages, `response.completed` or `response.incomplete` for Responses and a finish or block reason for Gemini. Image generation ends with `image_generation.completed`, image editing with `image_edit.completed`, speech with `speech.audio.done` and transcription with `transcript.text.done` or `transcription.done`; these image and audio paths also accept `[DONE]`. Treat a stream that closes earlier as a committed, uncertain attempt.

Never settle a completed event stream that reports no usage at the admission estimate. Record its usage as unknown, release its concurrency and keep its reservation until `usage.reconcile`, unless the route is free. The gateway does not add `stream_options.include_usage` to a chat completion, so a client must request the usage.

Only verified credential failures affect the shared state of a credential. Block it as `unauthorized` after 401, as `throttled` after 429, and as `exhausted` after 402 or after a 403 or 429 with a documented error type or code for missing balance, quota, subscription or entitlement. Any other 403 denies one request and changes no shared state. Read at most 64 KiB and 2 seconds of an error body, match only documented structured fields and never log, store or return the body.

Prefer the recovery time of the provider, bounded to 24 hours. Without it, back off exponentially from `KeyCooldown` on consecutive refusals: `throttled` up to 1 hour and `exhausted` from 10 times `KeyCooldown` up to 6 hours. Count attempts that started before a block as one refusal. Such an attempt cannot end the block when it succeeds. A later success or a new secret ends it. Admit one trial after an `exhausted` block. A quota counter without a usable reset expires one minute after its first observation.

A provider model that fails `Health.Failures` times in a row leaves selection for a cooldown, also without a probe. Start the cooldown at the last failure with `KeyCooldown`, which defaults to one minute. After it ends, admit one trial request: planning writes nothing, and admission claims the trial so that only one concurrent request tests the model. A failed trial doubles the next cooldown up to 1 hour. A success counts toward `Health.Recoveries`, and the later trials of that count do not wait for a new cooldown. A trial that ends without evidence about the model, such as a client cancellation or a client error, releases its claim, and a lost trial ends after 2 minutes. An attempt that started before the exclusion and a probe never lengthen the cooldown. Keep failover to healthy routes, isolation between workspaces and the rule that credential blocks do not count toward health. A probe stays the faster way to recover.

If every permitted route fails, answer with the most useful failure and the soonest `Retry-After` in the sanitized native envelope. If time alone excludes the permitted routes before the first attempt, answer 429 `rate_limit` with `Retry-After`.

A native `POST` to `/v1/chat/completions`, `/v1/responses`, `/v1/embeddings`, `/v1/messages` or `/v1/audio/speech` can omit `model`. It then routes through the workspace `DefaultAlias` with the same permission, grant, limit, pricing, fallback and shadow rules as a call that names that alias, and the upstream body carries the routed model. When the workspace has no default alias, reject the call as `invalid_request` before any provider call. An empty or null `model` is invalid.

Apply the tool name and type policies of the guard to every tool call block in requests and responses, including Anthropic `mcp_tool_use` blocks. An `mcp_tool_use` block has the tool type `mcp`.

Accept the envelopes that the supported coding agents send on ordinary calls and forward them unchanged: the `beta` query parameter, `context_management` and `safeguards` for `/v1/messages`, `beta` and `context_management` for its token count, and `client_metadata` for `/v1/responses`. Equal credentials in more than one header identify one caller. Reject different credentials.

Tool policies also cover a provider tool that a request enables without a tool list. A non-null `web_search_options` of `/v1/chat/completions`, including an empty object, is the tool with name and type `web_search`. Decide it before a provider call.

The URL alias is the only model selector of a native Gemini request. A body may repeat it as `models/{alias}` only in an `embedContent` request, in a `batchEmbedContents` item and in the `generateContentRequest` of `countTokens`, where it is required. Reject any other value before a provider call, and rewrite the value to the resolved provider model with the path. `countTokens` accepts `contents` or `generateContentRequest`, never both. Apply the same field rules, guard policies, capability requirements and input estimate to the wrapped request as to top-level fields.

Guard rules apply to the content, not to its JSON spelling, also in tool call arguments that protocols encode as a JSON document inside a string. A `\u` or `\/` escape in such a document does not change what a rule masks or blocks, in complete payloads and in assembled stream fragments. Tool call arguments that protocols carry as JSON values, such as Anthropic `input` and Gemini `args`, get the same decisions as the encoded form. In both forms, apply each rule to the document, to the document without insignificant whitespace, and to each key, string value, number and literal. Match a string value with its characters unescaped. Apply every mask to the original document once, so that no rule reads an inserted marker. An identifier key inside arguments does not turn a mask into a block. Release a masked JSON document only when the guard can decode it. Block a mask that would leave it undecodable, and every mask over a document that the guard cannot decode, such as one with duplicate keys. Arguments that are not a JSON document keep plain text masking.

A guard policy cannot inspect or mask encoded audio. When the workspace, customer or key policy has content rules, reject a request for audio output before dispatch: an `audio` parameter, a `modalities` or Gemini `responseModalities` value other than text or image, or a Gemini `speechConfig`. A token count returns no audio and is not such a request. Also block a response that carries encoded audio, because a provider can send audio that the request did not name. Record the rule `content.audio_output`. A call whose policies have only tool checks keeps audio output.

Gemini accepts the lowerCamelCase and the snake_case spelling of a field. Give both spellings of a Gemini built-in tool and of its executed code one tool policy identity, so that a name or type list entry in either spelling applies to both. Forward the spelling of the caller unchanged.

Derive the session of a request from `X-Delino-Gateway-Session`, otherwise from the identifiers that Claude Code, OpenCode and Codex document or publish in their source. Never treat a plain user identifier as a session. Accept at most 512 bytes, hash the value with the workspace, logical key and alias, and never log or store it. Prefer the route that served the session last, then the same account for the model that the request needs. Move the session after a successful fallback and drop it after 24 idle hours. Affinity never overrides eligibility.

Do not forward client session headers. Send a conversation ID only to a provider with a `SessionHeader`, as a pseudonym keyed with the installation key, workspace, logical key and account. It must not disclose a session name or content. If the request has no session, derive the ID from its first user message. This derived ID serves only the header and never selects a route. Never send an identifier header to a provider that does not document it.

A guard policy checks the fragments of a stream in assembled form. Group them by the numeric value of their protocol index, so that equal values in another spelling join one group. Fail the stream when an index is present and is not an integer from 0 to 2147483647.

On SIGTERM or SIGINT, `serve` stops accepting connections and gives requests in flight 15 seconds to finish. A request that finishes in this window settles normally, and an open stream is delivered in full. A request that has not passed admission, including a queued request, answers 503 and releases its hold and idempotency claim. A client disconnect still cancels its request. When the window ends, the gateway cancels the remaining requests and Realtime sessions, records them as uncertain with their holds and claims retained, then closes the database. A clean shutdown exits with status 0. A shutdown that cancels unfinished work exits with a failure status.

The idle timeout of a Realtime session measures both directions: a frame from the client or the provider restarts it, so silence on one side does not end an active session. The first-frame timeout limits the wait for the first provider frame. A first-frame, idle or total deadline of an established session records an uncertain `timeout`, whichever direction was waiting.

A guard policy checks the transcript of a streamed audio answer only as the assembled text of its response item, so that frame boundaries do not change the decision. An item is one chat choice or one Responses content part.

Price a request at one set of token rates. Select the highest price tier whose threshold the total input exceeds, including cache reads and writes, and apply it to all tokens of the request. Price a cache read without its own rate at the input rate. An Anthropic usage summary reports cache writes beside the regular `input_tokens`, and each write has the lifetime that `cache_creation` reports, or the default of 5 minutes. Price a 5-minute write without its own rate at 1.25 times the input rate. Price a 1-hour write at 2 times the input rate, or at the cache-write rate when that is higher. A cache-write rate of 0 applies to both lifetimes. Price any other cache write without its own rate at the input rate. An estimate uses the same tier rule and the dearer of the input and cache-write rates. A request with a `cache_control` field has the write rate of the longest lifetime that it asks for. In a `/v1/messages` stream, keep the lifetimes of the first report, because a later `message_delta` can count 1-hour writes as 5-minute writes, and take the totals from later events. A route rate wins over a catalog rate, also in the tiers of the catalog. A tier whose rates are all replaced still ends the tier below it. Cache rates and tiers never combine with an input rate from a different, higher source.

Resolve each catalog field by source in the order `manual`, `provider`, `models.dev`. A manual value wins until `model.set` clears it, and a sync never replaces it. Retain the replaced provider values so that a cleared field returns to them at once. Record the source and refresh time of each field.

Map a provider to models.dev only by the `ModelsDevID` of the preset that owns its base URL, never by its name. models.dev does not add a model to a provider that has its own successful index. Do not let a models.dev price of zero set `Free`. Treat it as a known rate of zero for a `subscription` preset. Leave a first price of zero unknown for a `metered` preset.

A sync must not apply a price change that sets a nonzero rate to zero or changes a rate by more than a factor of 4 in either direction. For this comparison, a cache read or write without its own rate has the input rate. Keep the current rates and one pending review for the model. `model.review` lists the reviews. `model.resolve` accepts or keeps one and must name the proposal that the person read. A kept proposal stays silent until it changes. A first price, the end of a zero price and a manual edit of any rate or tier need no review.

Download the documented models.dev catalog at most once a day for each installation. Claim the attempt in the state row before the request, and retry with an increasing delay after a failure. Send a conditional request with a generic user agent and no installation data. Validate the size, media type, field types and decimals, convert prices without floating-point arithmetic and keep the last good data. Embed a reviewed snapshot in the executable for offline use. `MODELS_DEV_URL` selects an HTTPS mirror or `off`.

Refresh a provider's own index daily and after a new credential, only if the provider allows `/v1/models`. Do not hold the state lock during the request. Never use a shared credential that is restricted to users or keys. Recheck the provider, the credential and the Hybrid policy lease after the secret lookup, before the request. Unlike a manual sync, a scheduled failure does not make the index stale.

For `catalog.search`, match original listings and aliases against the canonical provider ID. A query equal to an alias name, such as `together-ai`, returns that canonical provider. Return providers with curated setup defaults first, then manual entries, ordered by ID within each group. Only suggest documented API roots, key requirements, connection requirements and explicit native operation paths. Every preset with setup defaults names its `Kind`, and every remote one the vendor's `KeyURL`. Add a `subscription` preset only when the vendor's documentation permits use outside its own list of tools, and link its rules in `References.Policy`. Presets that share a key have the same `Service`. Never infer an endpoint from a listing URL or grant locality, model capabilities, prices or access from a preset.

The standalone installation accepts a plain HTTP base URL for a real provider only when the host is `localhost` or a loopback IP address. Registration, `model.sync` and health probes apply the same host rule.

Retirement reports join workspace-local catalog entries with primary and fallback routes, current key grants and the last 30 days of retained attempts and usage. Keep historical activity separate from potential impact. Only the planner can authorize a specific request.

A provider can require a bearer token for every operation (`Auth`), a conversation ID (`SessionHeader`) or the client's `User-Agent` (`ForwardUserAgent`). Accept only known values for the first two, so that a configuration cannot replace an authentication or protocol header. Without these settings, send only the headers of the native protocol. A provider at `opencode.ai` without a `SessionHeader` uses `x-opencode-session`, because OpenCode rejects inference without it.

`action.describe` publishes the inputs of all management actions, and an input error locates its first problem. Follow the [API contract](protos-delino-gateway-contract.md#action-descriptions) for both. A validator returns a problem with its location and keeps its existing error, so the error code does not change.

### Batch input

The provider runs the model that a batch input file names, so the gateway reads it. Refuse an upload with the `batch` purpose unless every line is a request whose `body.model` is the same model, in the exact spelling of the fields that the gateway reads. Keep only the model and content-free quantities with the file, never its content. Keep input sizes rather than token counts, so that the estimation settings of each route apply to the batch.

A batch can only start from a file with these facts. Plan the create request for that model on the account of the file: take the routes of the default alias, with the rates and facts that a route or the catalog has for the model. Apply the grants to the model, and refuse a model without token rates even when the workspace allows unknown prices. Reserve the estimate of all lines with the estimation settings of the selected route. Its token counts must not be below the sum of the estimates of the lines. The provider counts batch tokens apart from the token quota of its rate limit headers, so that counter neither excludes nor orders a route of a batch create, and dispatch does not consume it. The request counter still applies. An upload of batch input records no usage and has no charge.

A successful create keeps its reservation without usage and releases its concurrency. The first status or list read through the gateway that reports the final state of the batch records the reported usage once, for the key of the create request and the model of the file, at the rates of its admission. A usage summary without a provider charge can omit input media. Record its explicit media quantities. Fill an omitted quantity from the file only when the provider reports that every request completed. Keep any other batch on a priced route unsettled when the file has input media that the summary omits. A final batch without usage that completed no request releases the reservation. Any other final batch without usage stays unsettled. `usage.reconcile` closes a batch request at any time. A status read or cancellation never records the usage of the batch as its own. There is no background poll.

### Owned accounts and pools

A credential with an `Owner` is the upstream account of one person. The caller creates it only for themselves and only with `OwnAccount: true`, which records the attestation: the account is theirs, and the provider's terms allow the use. `Person` of an actor is the actor, or the creator of a service account.

An owned credential serves a virtual key only if all these conditions hold:

- The person of the key's owner is the owner of the credential.
- The person who received the presented token is the owner. Record this holder for each version at issue, rotation, derivation and scheduled delivery. A version without a holder does not qualify.
- The owner still has `use` in the workspace, and no recovery ticket reset their password after the attestation.

Check the conditions in the planner for the first route and every fallback, and again before dispatch. Playground, simulation, shadow requests and resource references use the same planner. A manual `model.sync` requires the owner as the caller. Health probes and scheduled model syncs can use an owned account while its owner is active, because they involve no other person. Only the owner can change an owned credential. Every change replaces the secret. Another manager of keys can only revoke it.

One credential can name further providers in `Endpoints` when one key works at several API bases of a vendor. They must have the same origin as its first provider. The first provider identifies the quota, the block and the session affinity of the account at all its providers. A session keeps its account for the model that the route names, also when the providers have different upstream IDs for it. An upstream resource, such as a file or a stored response, stays bound to the provider that created it, because another API base of the account can lack it. Scope this state by owner, so that another person cannot join it with an `Account` or `QuotaGroup` name.

A pool has one owner, a strategy, members with tiers and a model map. Every member is an owned credential of the pool owner. Validate this for `pool.set`, `config.preview`, `config.apply`, `config.rollback`, `backup.restore` and Hybrid publication, and filter the members again in the planner. A document cannot add, change or replace a pool of another person. A restore in place keeps the pools of other people in their current state, also a pool that the archive does not contain. It does not bring back their removed pools, or the routes to them. A restore into another workspace drops the pools of people without access to it. `credential.revoke` removes a member and keeps the pool.

An alias route names either a provider or a pool. Resolve a pool route for each request from the current members, their providers, the operation and the model catalog. Never resolve it to a model that the catalog does not list for the provider. Each account gives one candidate for each of its providers that offers the model, next to each other. The first one that the grants, the request limits, the health and the admission permit and that did not fail for this request serves. The budget and the limits of one provider therefore never hide another provider of the account. If an alias also names an account of the pool directly, the first of these routes that can serve the request takes part, also with regard to the price and the budgets. Facts that belong to one provider, such as region, version and retention, are not valid on a pool route. Order candidates by the matched rule, session affinity, `Priority`, `KeyPriority`, the listed place of the pool, the tier and then the strategy. An account of a higher tier has no session affinity while a lower tier can serve. A lower tier whose accounts the admission refuses now, by a budget, a limit, a full execution slot or an earlier request in the queue, cannot serve. The session then keeps its account and its prompt cache, because a higher tier serves this request in any case. Decide again for each request, so that the first request that the lower tier can take returns there. Strategies are `reset_soonest` (default), `balanced` and `ordered`. A person without the pool's ownership learns only the name of the pool, not its accounts.

A plan of an owned account holds its name, fee, billing cycle and usage windows. A window has a length and one anchor: the first use, a rolling period, a calendar boundary in a time zone, or the billing cycle. Offer a default only for a fact that the vendor documents. A first-use window starts when its first request arrives, because the usage record has that time. A plan update keeps the start of each first-use window that both plans have. Only the owner sees the plan, the windows and the spending in `account.usage`. A person with `manage` sees the status of other accounts. The owner can change the plan without the secret, but nothing else.

Read a vendor's usage only from an API that the vendor documents, at its constant URL and with the owner's key, and only if the provider has the base URL of that vendor's preset. At present these are OpenCode Go and MiniMax M Plan. The Synthetic quota page does not define its fields, and Kimi and StepFun document no usage API, so do not call them. Claim each request in the state before it starts, so that one replica sends it, and hold no lock during the I/O. Bound the time and the body, follow no redirect and reject an answer that does not match the documentation. Keep the last valid report and the last answer to the key after a failure, and increase the interval. Ignore an answer after a change of the key or the owner's access.

A report blocks an account only when the vendor refuses all its requests, until the reported reset. A report with allowance ends a block from an earlier report, and an `exhausted` block for which the provider named no time. It never ends a throttle, a time that the provider named or a rejected key. If a longer block of a report covers such a refusal, keep the refusal and apply it again when a later report ends that block. For the other windows, estimate the use from the usage records of the present owner at list prices. Calculate the list value from the recorded rates and quantities, and never from a charge that the provider reports. An estimate never blocks an account. It only orders the accounts of `reset_soonest` and can raise an alert. Project the depletion of a pool with several available accounts only from windows with a known allowance in USD, and weight each account by it. Publish no depletion after the first reset of any window of an available account, also of a different length. Calculate each rate from the start of the window to its measurement, and project from the latest measurement, so that an old report gives the same time on every read. Keep a projected time that has passed for one hour after the latest measurement. A measured end of the allowance stays until the reset. That strategy prefers the soonest reset of a window with allowance, then accounts without data by last use, then accounts with a used-up window.

`account.connect` creates the missing providers of a catalog service, one credential and the pool membership in one transaction. It reuses a provider with the same base URL. If there are several, prefer the providers that the existing account uses, then the name of the preset. A call for an existing account keeps all its providers. Any error leaves no change.

### Text for AI agents

`GET /llms.txt` tells an AI agent how to send requests and how to operate the gateway, with links to the documentation, `action.describe` and the MCP command. An installation and Gateway Cloud return the same embedded file. It needs no sign-in, reads no state and contains nothing about the installation. Update it when a documentation address, an inference path or the MCP command changes.

### Role changes

A team binding sets the effective role of a person in that team. Without it, the organization role applies. `role.bind`, `role.remove` and `team.transfer` on a team protect an organization owner also when a team binding gives a lower effective role. Only an actor whose effective role in the team is `owner` can make these changes.

### Service accounts

A service account is a management identity for a program. A person who can manage roles creates it with `service.create` in a team, an organization or one workspace. For a workspace ID in `Scope`, the service reports the team in `Scope` and the workspace in `Workspace`, and it has no access to other workspaces of the team. Its authority is the intersection of its own permissions, its role and the current role of its owner. It cannot manage identities: services, roles, teams, workspaces, invitations and sessions always need a person.

`ExpiresAt` is optional. It must be in the future and at most 365 days away. Without it, the service lasts until someone revokes it or its owner loses access. Authentication rejects the token from that instant. The purge that removes expired sessions also removes the expired service, its role and its token digest, and virtual keys that the service owns then stop. `identity.list` reports the expiry to people who can manage roles in the scope and to the service itself.

### Embedding

An embedding server with an external directory can instead supply a verified membership ID, organization ID and role for each call. In this mode only an explicit team or workspace creation provisions a workspace. The managed store records pending notifications with the creation and delivers them outside the write lock. Service and key owners must still have the same membership. Standalone installations reject directory identities.

A server can open a separate managed installation with an explicit database URL and encryption key. The embedding server authenticates the subject before each management call. The first `identity.list` creates a private organization, team and workspace atomically. A subject has a stable local actor ID and no installation role, password or session. Subsequent workspace calls use the same grant checks and audit trail as the operator command.

The managed interface exposes native inference, maintenance and an explicit subset of management actions. The embedding server serves its HTTP handler through the managed installation, which gives it the drain of `serve` at shutdown. It excludes local authentication, installation management, secret references, webhooks, public status labels and workspace archives. A real provider requires a credential and an HTTPS base URL approved by the embedding server. The approval receives the complete base URL, including its path. Apply this approval to `provider.set` and to every provider of a document that `config.preview`, `config.apply` or `config.rollback` would activate. Remove unapproved endpoints from a `config.import` proposal. `ExecuteAs` takes a subject that the embedding server verified. `ExecuteService` takes the bearer of a [service account](#service-accounts) and no other credential. Both use the same grant checks, restrictions and audit trail, and only a subject can create teams, workspaces and services. The standalone command does not select this mode or accept external subjects.

For a Hybrid publisher, validate the structure of the complete settings map before publication. One credential name can refer to several providers of a workspace only if they have the same origin, with or without a pool. The installation remains authoritative for the actual bindings, workspace membership and exact provider registry.

## Storage

Use `delino_gateway_state` for installation state. Refuse initialization if the previous `openproxy_state` table is visible. The new installation ID, encryption contexts and authenticated backup header require a separate installation. Follow the [transition guide](../oss-servers/gateway/OPERATIONS.md#moving-from-openproxy) before changing traffic.

Store bulk data that replicas share, such as the models.dev catalog, in `delino_gateway_documents`, never in the state row. Each document has a kind, a schema version and a content version, and is encrypted and authenticated with the installation key. In workspace state, store models.dev facts only for models that a route uses or an operator edited. `model.list` adds the other models when it reads them. Both modes create the table at startup.

Use UUID v7 internally. Commit budget, queue, revocation, request identity and settlement transitions under PostgreSQL transactions across replicas. Avoid remote I/O in transactions. Keep media at its originating provider. R2 migration does not apply because the proxy has no copy. Recheck workspace grants, account and expiry on each reference. No grant covers a provider conversation or container, so reject a Responses API request that names one in `conversation` or in the `container` of a `code_interpreter` tool, also in the tools of an input item. A container object with `type: auto` names none. Keep the same keys in metadata, tool arguments and schemas unchanged.

A file or batch list page with no visible items can still have more results. Return an opaque `last_id` for the next `after` query. Store it separately from resource grants, scoped to the workspace, key, account and resource kind. Expire it after 15 minutes or at grant expiry, whichever comes first.

The store locks one encrypted row per installation with `SELECT FOR UPDATE`. Schema version 1 stores a JSON snapshot encrypted with AES-GCM. All workers share the same installation key. This serializes writes and makes transaction cost proportional to retained state. Rehearse load with realistic retention before choosing capacity. Schema changes require compatibility and rollback tests. Preserve pending reservations and idempotency claims across restarts.

Limit the management audit log, because anyone who can reach the server can add entries to it. Keep at most the 1,000 newest entries of calls without an actor and, separately, the 1,000 newest refused calls of authenticated actors. Age (`AUDIT_TTL`) alone removes every other entry, including a `playground` or `model.sync` call that fails after its recorded intent. Count each refused call by action and outcome code, never by a value of the caller, and drop a total after `AUDIT_TTL` without another refusal. `audit.list` without a workspace returns each total as a row with `Count` and the time of the latest refusal. The expiry sweep also applies the limit to calls without an actor that an earlier version recorded.

Workspace archives contain the ledger accounts for that workspace. Reject inline secrets in archived configuration and grants. Do not apply that check to usage records. Their tags, customer and run values are caller labels, and every recorded value must survive backup and restore. Preserve live counters in place. For an empty destination, remap the workspace prefix and lifetime and calendar balances only after validation and confirmation. Reject portable imports with unsettled work or missing balances. Historical grants confer no authority. Explicitly mapped roles require fresh authorization on an isolated destination team and an audit entry per binding. Bind the confirmation to the actor, destination, grants and mappings. Older archives without ledger data support in-place recovery only.

## Security

Both `bootstrap` and `serve` require `DATABASE_URL` and `MASTER_KEY`. Use the [installation settings](../oss-servers/gateway/OPERATIONS.md#installation-and-environment) without a project prefix. Bind locally by default, terminate TLS before accepting remote clients and use a separate management identity. Resolve provider secrets locally. Deny unverified grants, missing capabilities and unpriced work by default. Mock routes stay isolated and free.

A `SECRET_STORES` entry with the purpose `provider` approves one provider origin in `Origin`: an HTTPS origin, or an HTTP origin of `localhost` or a loopback address. `credential.set` and `account.connect` accept its `Ref` only for a provider whose base URL has that origin. Before each read of the secret store, check again the origin of the URL that receives the secret, for inference, model syncs, health probes and plan usage reports. A refused reference reads no store and sends no upstream request. The scheme, host and port must match as written, without regard to case, and a non-ASCII host never matches. An entry without `Origin`, from an earlier release, keeps the registry valid but does not resolve until the operator adds the approval. The saved credential then works again without another `credential.set`. A malformed `Origin` on a `provider` entry is an incorrect entry, which makes the registry invalid. `delivery` entries do not use `Origin`.

Preview, apply, rollback and workspace archives reject inline credentials: fields named like secrets and a provider `BaseURL` with userinfo, a query or a fragment. Operator-chosen names that key a collection are not field names. Read names, guard patterns and other text as data, so every value that a settings action accepts stays usable in the configuration and grants that these actions check.

Each revision that `config.apply` or a confirmed `config.rollback` adds records the actor ID of the caller, which `config.history` returns as `Actor`. Omit `Actor` when the applier is unknown: the baseline of an externally provisioned configuration and revisions that an earlier gateway version stored. An earlier version that rewrites the state after a downgrade discards the recorded actors.

The embedded console can request a local login cookie on a same-origin request. Scope each host-only cookie to the management procedure and the personal session's expiry. Set HttpOnly, SameSite Strict and Secure, with a Secure exception for loopback HTTP. Require same-origin fetch metadata and the matching session ID on each cookie-authenticated request. Recheck the account, expiry and grants. Reject mixed bearer and console credentials. Clear the cookie when the user revokes the current session.

Derive the password of `login`, `accept` and `reset` and the archive key of `backup.create` and `backup.restore` outside the state lock, so that a derivation delays no other change. Each process runs at most half as many of these derivations as it has CPUs at once, and at least one. A call waits for its turn until its deadline. Derive an archive key only for a caller who can run the action. The transaction then checks the state again. It creates no session if the ticket is spent or if the account is gone or has another email address or password than the one that the call compared. Authentication, grants, the snapshot, the confirmation and the restore of an archive stay in one transaction.

The uncached Gateway tasks `dev` and `dev:gateway` receive `STORE_*` for local store credentials referenced by name. Keep these variables out of other workspace tasks and global environment settings.

The optional `OPENAI_BILLING` setting maps one OpenAI project to a workspace and provider account. Use the [daily billing settings](../oss-servers/gateway/OPERATIONS.md#daily-billing) and a separate local admin token. Replicas select and claim one complete UTC day in a single PostgreSQL transaction before calling the fixed Costs endpoint. Prefer periods with no attempts, then the oldest attempt among periods whose refresh interval has elapsed. Retain the last verified USD statement across failed refreshes. Recompute differences from retained local usage on read. Never include statements or admin credentials in Hybrid exchanges.

## Logging

Use slog, metrics and traces with request IDs and outcome codes. Exclude bodies, tokens, secret references and upstream diagnostics.

## Build and Test

Run `go test -race ./apps/gateway ./cmds/delino-gateway/... ./oss-servers/gateway/... ./protos/delino/gateway/...` from the root. Set `DELINO_GATEWAY_TEST_DATABASE_URL` to a disposable PostgreSQL database for the integration tests. Exercise replica races against an isolated PostgreSQL database. Keep live accounts separate from mock and Hybrid peer checks.

Use `pnpm dev` to start the Gateway with the workspace or `pnpm exec turbo run dev:gateway` to start it alone. Both tasks use the [shared development launcher](repository-environment-contract.md#local-development-injection). If the repository root contains `.infisical.yaml`, the launcher loads the [installation settings](../oss-servers/gateway/OPERATIONS.md#installation-and-environment) from `/gateway` in the Infisical `dev` environment. An export failure stops either task. Without the file, both tasks use the shell environment.

If `DATABASE_URL` or `MASTER_KEY` is missing or blank after this step, the workspace task skips the Gateway and the standalone task fails. Both tasks report build and server failures to Turbo.

Both tasks use [Portless](repository-environment-contract.md#frontend-development-urls) for the API and console at `https://gateway.oss.localhost`. With `PORTLESS=0` or direct `dev:app`, the listener defaults to `127.0.0.1:13800`. The standalone executable keeps its installation default. Turbo builds the [console bundle](apps-delino-gateway-contract.md#build-and-test) before launching the Gateway. If you call `dev:app` directly, run `pnpm --filter @apps/gateway build` first.

Run `pnpm build`, `pnpm lint`, `pnpm typecheck` and `pnpm test` for the workspace. Run `go generate ./oss-servers/gateway/catalog` to refresh the inventory and the models.dev snapshot at candidate time and review changes against the source catalogs. Tests must use a local server instead of models.dev. Use pinned OpenAI, Anthropic and Gemini clients against two local replicas for native request and response checks. Follow the [SDK rehearsal](../oss-servers/gateway/acceptance/README.md) and [packaging checks](../oss-servers/gateway/packaging/README.md) on a clean revision.

## Operator diagnostics

Project credential quota, cooldown and block reason from the routing state under the same workspace, provider, account and quota group as dispatch. Show provider and model observations separately from key failures. Keep these diagnostics on authenticated management calls. Public status uses only the configured publication fields.

Public status labels are unique in the installation. Reject a new label that another workspace publishes, without naming that workspace. Keep a shared label that an earlier version saved, and add a number to each later row in the order of the workspace IDs, such as `Assistant (2)`. Never publish a workspace ID.

An `incident` rule with a `Destination` raises one webhook event, with one event ID, for each open incident of a provider and model. Keep this fact apart from the delivery record until the incident recovers, so that delivery retention cannot announce an open incident again.

Keep a held webhook delivery for 30 days from the hold and allow its replay during that time. Then discard it, count it in `Discarded` of `monitor.get` and log the count. A replay ends the hold. Retention never discards an unacknowledged delivery that is not held.

The rule kinds `pool`, `credential` and `renewal` watch owned accounts and pools, with and without a `Destination`. A renewal and an expiry alert once for each date.

A monitoring rule without a `Destination` records its alerts in the workspace and never makes an outbound call. It cannot set `MaxAttempts`. Keep each alert for 30 days and at most the 1,000 newest alerts per workspace. Return them in `Alerts` of `monitor.get`, apart from webhook `Deliveries`. A destination always names an endpoint that the installation operator registered, never a URL.

## Dependencies and Integrations

PostgreSQL, versioned Connect bindings, provider APIs and local secret stores.

## Change Triggers

Update this contract and affected consumers when interfaces, persistence or permissions change. Update the project index for ownership changes.

## References

[Project](project-delino-gateway.md) · [Defaults](repository-defaults.md) · [Workflow](repository-workflow-contract.md)
