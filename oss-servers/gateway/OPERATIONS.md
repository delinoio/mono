# Delino Gateway v1 operator guide

Start with the [local quickstart](README.md). This guide describes the interfaces of the development preview. Check each provider's supported API version, regions, retention terms, prices and available quota before sending customer data.

## Moving from OpenProxy

Delino Gateway requires a new installation. It cannot read OpenProxy databases or workspace backups. Startup and bootstrap stop if the previous installation table is visible. Keep the original binary, database, backups and keys for recovery.

1. Drain traffic on the old installation. Reconcile pending requests, charges and Hybrid events. Do not replay requests with an unknown outcome.
2. Install `delino-gateway` with a separate database and installation key. Remove the `OPENPROXY_` prefix from server settings and secret references. Replace it with `DELINO_GATEWAY_` for [CLI variables](#cli-and-management-api).
3. Bootstrap a new owner. Recreate workspaces, grants, routes, provider credentials and spending limits. Account for prior usage before you enable traffic. Issue new service tokens and inference keys.
4. Update management clients and Hybrid peers to the `delino.gateway.v1` Connect services. Replace `X-OpenProxy-*` with `X-Delino-Gateway-*` in clients, proxies and webhook receivers. Native provider API paths stay the same.
5. Update dashboards and alerts to use the `delino_gateway_` metric prefix and the `delino-gateway` trace service. Verify readiness, login, Mock inference and delivery before switching clients.

## Installation and environment

When upgrading an existing Delino Gateway installation, remove the `DELINO_GATEWAY_` prefix from server settings on every replica. For example, rename `DELINO_GATEWAY_DATABASE_URL` to `DATABASE_URL` and keep the same `MASTER_KEY` value. Update deployment scripts and any references to renamed credentials in `SECRET_STORES` and `OPENAI_BILLING`. CLI variables keep their prefix.

Use a dedicated PostgreSQL database. Give replicas the same database URL, installation key and security settings. Do not generate a new key when you restart. Terminate TLS before remote access. Restrict ingress to trusted clients and restrict outbound traffic to approved provider and integration endpoints. Disable body, credential and query logging at intermediaries.

For password sign-in, invitation acceptance and password recovery, each process allows ten failed or in-flight attempts per email or ticket and per client IP within a rolling 15-minute failure window. A refused request returns HTTP 429 with `Retry-After`. Counts are local to each replica and a restart clears them.

The gateway uses the connecting IP by default and skips IP counting for loopback peers. For a reverse proxy that reaches the gateway over a non-loopback connection, such as one on the host of a Docker Compose installation, set `TRUSTED_PROXY=true` so its users have separate IP counts. Ensure only the trusted proxy can reach the gateway listener and configure it to set the final `X-Forwarded-For` entry to the verified client IP. Without this setting, all users of a non-loopback proxy share its IP count.

For a Linux archive, verify its SHA-256 digest against the `SHA256SUMS` file of the release, extract the executable and keep the bundled licenses and notices. For a locally built image, select the tag for your architecture. The container runs as UID 65532. Use a database address reachable from inside the container. The example relies on environment variables already injected by a secret manager.

```sh
docker run --rm -p 127.0.0.1:8080:8080 \
  -e DATABASE_URL -e MASTER_KEY \
  "$DELINO_GATEWAY_IMAGE" serve
```

On SIGTERM or SIGINT, the gateway waits up to 15 seconds for requests in progress and then records unfinished requests as uncertain. Allow at least 35 seconds before the process is killed. For example, use `docker stop -t 35` because the Docker default of 10 seconds ends the wait early. A request that the gateway has not yet admitted answers 503 without contacting a provider.

Set `DELINO_GATEWAY_IMAGE` to the verified image reference for this example. For a new installation, run the same image once with `-i` and `bootstrap owner@example.org` instead of `serve`. Pipe the password to standard input and protect the session output. Never bake credentials into images.

| Setting                                                             | Value and default                                                                                                                                                                                                                                                                            |
| ------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `DATABASE_URL`                                                      | Required PostgreSQL URL. Use verified TLS for a remote server.                                                                                                                                                                                                                               |
| `MASTER_KEY`                                                        | Required base64 string encoding exactly 32 random bytes. Store separately from database backups.                                                                                                                                                                                             |
| `ADDR`                                                              | HTTP listener, default `127.0.0.1:8080`. The image sets `:8080`.                                                                                                                                                                                                                             |
| `TRUSTED_PROXY`                                                     | Optional, default `false`. With `true`, password attempt limits use the last IP in the last `X-Forwarded-For` header.                                                                                                                                                                        |
| `OIDC_ISSUER`, `OIDC_CLIENT_ID`                                     | Set both for OIDC. Use an HTTPS issuer and the intended audience. Off by default.                                                                                                                                                                                                            |
| `REQUEST_TTL`, `AUDIT_TTL`, `USAGE_TTL`, `IDEMPOTENCY_TTL`          | Positive Go durations such as `720h`. Defaults are 30 days, 365 days, 365 days and 24 hours respectively. Preserve active and unresolved work.                                                                                                                                               |
| `SECRET_STORES`, `WEBHOOKS`                                         | Optional local JSON arrays. See the integration sections below.                                                                                                                                                                                                                              |
| `OPENAI_BILLING`                                                    | Optional JSON array for [daily billing](#daily-billing).                                                                                                                                                                                                                                     |
| `MODELS_DEV_URL`                                                    | Source of the daily [model catalog](#model-catalog-values). Default `https://models.dev/api.json`. Set an HTTPS mirror URL, or `off` to send no request.                                                                                                                                     |
| `PUBLIC_ORIGIN`                                                     | Optional origin that clients use to reach this gateway, such as `https://gateway.example`. Managed video links (`polling_url`, `urls`, `unsigned_urls`) start with it. Without it they are root-relative paths. Use HTTPS, or HTTP for `localhost` or a loopback address. Do not add a path. |
| `STOP_ATTEMPTS`                                                     | Attempts for runtime stop notifications, from 1 to 20. Default 1.                                                                                                                                                                                                                            |
| `HYBRID`, `HYBRID_TOKEN`, `HYBRID_SIGNING_KEY`                      | Optional installation policy sync. Configure all three together.                                                                                                                                                                                                                             |
| `OTEL_EXPORTER_OTLP_ENDPOINT`, `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` | Optional OTLP HTTP endpoint or trace endpoint. Prefer HTTPS. Without an endpoint the gateway does not export traces.                                                                                                                                                                         |

The audit log also has a size limit that no setting changes. It keeps the 1,000 newest entries of calls without a signed-in actor and, separately, the 1,000 newest refused calls of signed-in actors. `audit.list` without a workspace adds rows with `Count`, which hold the total of refused calls for each action and outcome.

For development with `pnpm dev` or `pnpm exec turbo run dev:gateway`, supply installation settings in the shell or in the Infisical `dev` folder `/gateway`. If the repository root contains `.infisical.yaml`, both commands load that folder before they check the settings. Infisical values override shell values. Keep `ADDR` and Portless settings in the shell.

The development API and console share <https://gateway.oss.localhost> with the default Portless proxy. Set `PORTLESS=0` to listen on <http://127.0.0.1:13800> or your own `ADDR`. Set `DELINO_GATEWAY_URL` to the development URL when you use the CLI.

### Docker Compose installation

`delino-gateway init` writes a single-host installation. Follow the [quickstart](README.md#install-with-docker-compose) to start it. Run the following procedures in the directory that contains `compose.yaml`.

- **Settings.** `.env` supplies `MASTER_KEY` to the gateway and the database password to both services. Add other [settings](#installation-and-environment), such as `REQUEST_TTL`, to the `environment` map of the `gateway` service. Do not change `MASTER_KEY`, the database password or the project `name` after the first start.
- **Backup.** Run `docker compose exec -T postgres pg_dump -U delino_gateway -Fc delino_gateway > gateway.dump`. Keep `.env` in a different protected location. You need both to recover. If you lose `.env`, nobody can read the database or its backups.
- **Upgrade.** Read [Backup, upgrade and rollback](#backup-upgrade-and-rollback) and back up the database. Change the image tag of the `gateway` service and run `docker compose up -d --wait`. Keep the same PostgreSQL major version.
- **Remote access.** The gateway port accepts connections only from the host. Put a TLS endpoint in front of it. PostgreSQL publishes no port.
- **Removal.** `docker compose down` keeps the data. `docker compose down --volumes` deletes the database permanently.

### Health endpoints

Use `GET /livez` for process health and `GET /readyz` before routing traffic. Both return HTTP 204 on success. HTTP 503 on readiness indicates a database or Hybrid policy problem. Scrape `GET /metrics` privately on each replica. Counters distinguish real and Mock traffic. `GET /status` exposes only the status fields selected for publication. `GET /llms.txt` returns a fixed public text for [AI agents](#ai-agents-that-operate-the-gateway).

## CLI and management API

Run `delino-gateway version` to identify the binary. Use `delino-gateway bootstrap EMAIL` once, `delino-gateway serve` to start and `delino-gateway login EMAIL` for a personal session. Supply passwords through a pipe or `DELINO_GATEWAY_PASSWORD`. Use `delino-gateway rpc ACTION [--input FILE|-] [--json]` for operations. Input defaults to `{}`. Text is the default output. Keep secrets off the command line and redirect sensitive results to a protected destination. Set `NO_COLOR` to suppress colored errors.

`DELINO_GATEWAY_URL` defaults to `http://127.0.0.1:8080`. Use an HTTPS URL for remote installations. `DELINO_GATEWAY_TOKEN` supplies the management bearer token. `DELINO_GATEWAY_WORKSPACE` selects the workspace for scoped actions. The flags `--url` and `--workspace` override the corresponding environment variables.

Add `--save` to `login` to [keep the login](../../cmds/delino-gateway/README.md#sign-in) in the OS keychain or in a private file. Use `delino-gateway login --token --save` for a service token on standard input, `delino-gateway whoami` to check the login and `delino-gateway logout` to revoke and delete it. The environment variables win over a saved login.

Direct clients use Connect JSON over `POST /delino.gateway.v1.ManagementService/Execute`. Set `Content-Type: application/json`, `Connect-Protocol-Version: 1` and `Authorization: Bearer <management token>` for authenticated calls. The request contains an action name, workspace ID and JSON object encoded as a string. Generated clients can set the `operation` enum in place of `action`. Set only one selector. Keep each Connect message within the 16 MiB gateway request limit. A `backup.restore` message can have up to 64 MiB if it is uncompressed and comes from a signed-in caller. The gateway refuses a larger request with `resource_exhausted` and changes nothing.

```json
{
  "action": "request.get",
  "workspace": "workspace-id",
  "inputJson": "{\"ID\":\"request-id\"}"
}
```

Read `requestId` and decode `resultJson` once. On failure check the Connect code, `X-Request-ID` and the common error code and retry guidance in the error details. Check the audit outcome before retrying any mutation.

### Discover actions and correct inputs

Run `delino-gateway actions` to list all management actions with their minimum permission. Run `delino-gateway actions ACTION` to see the input schema and an example of one action. Add `--json` for the complete description. Other clients call `action.describe` with `{}` or `{"Action":"alias.set"}`. Any signed-in person or service account can call it.

A description contains the input as a JSON Schema (draft 2020-12), an `Example`, the `SecretFields` that carry a secret and the `SecretResults` that show a secret once. Send and store these values privately. `ReadOnly` marks an action that changes nothing except the audit log. Ask a person before you run an action with `Destructive`, which removes access, settings or data, stops work or replaces the complete configuration. An action with `Available` set to false does not work on this deployment.

If you can correct the input, the error details also contain a `message`, the `field` with the problem and a `hint`. The field is a JSON Pointer into the input. For `config.preview` and `config.apply` it continues into the YAML document, for example `/YAML/Aliases/coding/Routes/0/Provider`. The text never repeats an input value.

```sh
printf '%s\n' '{"Name":"coding","Routes":[{"Provider":"demo","Modle":"demo-v1"}]}' |
  delino-gateway rpc alias.set --input -
```

The command prints the code, the Request ID and the problem to standard error:

```text
level=ERROR msg="command failed" reason="check the action name and input fields" code=invalid_argument request_id=... message="This field is unknown." field=/Routes/0/Modle hint="Did you mean Model?"
```

### Console navigation

After you sign in with your installation email and password, you can reload the same tab without signing in again. This requires cookies and tab storage. Reloading does not extend the 12-hour session. Use **Sign out** to revoke it.

Use **Models** to sync a catalog, compare models and check retirements. Use **Usage** to filter records, group costs, compare statements or settle a verified charge. Date and time inputs use the browser's local time zone. **Health** includes budget alerts, the audit log and webhook delivery. Installation owners can check Hybrid and retry held deliveries under **Access**.

Under **Configuration**, review LiteLLM import warnings and preview the corrected YAML before you apply it. For rollback, inspect the revision history and preview a version. For a restore, supply the archive and password. Review the changes in the dialog before confirming. Closing the preview leaves the current settings in place.

### People, service accounts and keys

- Use `identity.list` for visible organizations, teams, workspaces and permissions. Use `organization.create` with `Name`, `team.create` with `Organization, Name` and `workspace.create` with `Team, Name`. A new team includes a workspace. In the console, open Access to manage personal sessions and authorized scopes even without a workspace. The directory reports `InstallationOwner` for the caller and indexes `Permissions` by organization, team and workspace ID.
- Use `invite` with `Email, Scope, Role`. Send the ticket privately to the person who will call `accept` with `Token, Password` within 24 hours. Roles are `owner`, `admin`, `member` and `viewer`. Use `role.bind` with `User, Scope, Role` or `role.remove` with `User, Scope`. For `team.transfer`, specify `User`, the old team in `Scope`, the destination in `Team` and the new `Role`. Check organization grants separately. A team binding replaces the organization role in that team. Only a person with the `owner` role in the team can change the team memberships of an organization owner.
- Personal sessions last 12 hours. Use `session.list` and `session.revoke` with `ID`. For password recovery the installation owner calls `recover` with `User`. The user calls `reset` with the one-time `Token` and a new `Password` within 15 minutes. Link OIDC again after reset. Use `oidc.link` while signed in, then `oidc.login`, each with a verified ID token in `Token`.
- Use `service.create` with `Name, Scope, Role, Permissions` and optional `ExpiresAt` to give a program or an AI agent its own management token. Set `Scope` to a team, an organization or a single workspace ID. Assign only required rights from `view`, `use`, `manage` and `manage_keys`. `ExpiresAt` is a future RFC 3339 time at most 365 days away. Without it, the token lasts until you revoke it. The creator owns the service account, and the token stops when the creator loses access. A service account cannot manage people, roles, teams, workspaces, sessions or other service accounts. Virtual keys that it issued for itself stop when it does. Set `Owner` in `key.issue` to a person for keys that must last longer. Check `identity.list` for the expiry. Use `service.revoke` with `ID`. Keep the management token separate from virtual and ephemeral keys.
- Issuance, rotation and delegation require both `manage` and `use`. Use `key.issue` with `Name`, optional `Owner`, `Models`, `Providers`, `ExpiresAt` and nonnegative `Requests`, `Tokens` and `MicroUSD`. Capture the returned token once. Use `key.update` with `KeyID` to narrow access. For `key.derive`, specify the parent `KeyID`, a future RFC 3339 `ExpiresAt` and optional `RunID`. Child activity counts toward ancestor limits.
- Rotate with `key.rotate` using `KeyID` and optional nonnegative `OverlapSeconds` (default zero). Both versions use the same limits. Inspect `key.list` for last use. Call `key.revoke` with `KeyID, VersionID` to end overlap early, or with only `KeyID` to disable the logical key and its descendants.
- Use `key.schedule` with `KeyID`, future RFC 3339 `At`, `Destination` and optional `OverlapSeconds`. If delivery fails or remains unconfirmed, check the destination independently. The previous key keeps its original conditions. Cancel a pending schedule with `key.cancel` and provision a fresh replacement. Never resend an unconfirmed token.
- Use `run.start` with `KeyID`, optional `ParentID`, registered `Runtime` and caps. Inspect `run.list` or `run.get` with `RunID`. Submit `tool.record` with `RunID, RequestID, CallID, Name, DurationMS, Outcome` and optional `Rule`. Outcomes are `success`, `failed` or `blocked`. Omit tool arguments and results. Use `run.stop` to block the subtree. A notification failure does not undo the stop. Check `NotificationFailures`. Use `run.confirm` only after verifying external termination. Check incurred cost separately.

### Provider health and capacity

Inspect a provider under **Providers** or call `provider.list`. Each configured real model reports attempts, successes, errors, timeouts, mean latency in milliseconds and success rate from 0 to 1. Samples include completed probes and inference attempts. Key authentication and quota errors do not count as provider outages. A model with no observations has unknown status and null measurements. Observations older than one hour are stale. Check incident and recovery times before changing a route. A model that failed `Health.Failures` times in a row recovers without a probe: requests skip it for `KeyCooldown` after the last failure, then one request tries it. If that trial fails, the wait doubles up to 1 hour. When no other route can serve, the gateway answers 429 `rate_limit` with `Retry-After` during the wait.

Inspect **Provider keys** or call `credential.list` to see the active cooldown with its cause and the remaining requests and tokens. The console shows `Error` for a key that the gateway could not read at the latest attempt. It shows `Reconnect needed` for [an account of your own](#plan-windows-and-usage) that needs its owner for another reason, such as a key that the vendor's usage check rejected. Credentials in a shared quota group report the same counters. Zero means exhausted. A null counter means that no current value is available. Check the observation and reset times before you retry.

Some providers report a remaining count without a reset time that the gateway can read. The gateway accepts a duration such as `20s`, an RFC 3339 time and a bare number of seconds. For any other value, the counter limits dispatch for one minute after the first observation and then becomes unknown. The route recovers without a new request or an operator action. `RequestsResetAssumed` or `TokensResetAssumed` is true while `RequestsReset` or `TokensReset` shows this assumed end.

#### Blocked credentials

`Block` gives the time when a blocked credential returns to selection in `Until` and the cause in `Reason`. It is null for an available credential.

| `Reason`       | Provider response                                                                                                                                                            | Time out of selection                                                                                                                                            |
| -------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `throttled`    | 429                                                                                                                                                                          | `Retry-After`, or the reset header of an empty counter or `X-RateLimit-Reset`. Without these, `KeyCooldown`, doubled for each consecutive throttle up to 1 hour. |
| `unauthorized` | 401                                                                                                                                                                          | `KeyCooldown`                                                                                                                                                    |
| `exhausted`    | 402, or a 403 or 429 with a documented error code for an empty balance, a used quota or spending limit, an expired subscription or a subscription that the key does not have | `Retry-After`. Without it, 10 times `KeyCooldown`, doubled for each consecutive refusal up to 6 hours.                                                           |

The gateway honors a time from a provider for at most 24 hours. A `KeyCooldown` above a limit in the table replaces that limit. When an `exhausted` block ends, one request tries the credential while others wait for up to 2 minutes. A successful request ends the block and resets the backoff. To end a block after you add balance or renew a subscription, call `credential.set` for the same name. A successful model listing does not end a `throttled` or `exhausted` block.

Any other 403, and a 429 for a model outside the subscription, denies one request. It does not block the credential.

### Secret references

Use a separate binding for each workspace and purpose. For example, the following value for `SECRET_STORES` names a local token environment variable. Obtain that token from a secret manager.

```json
[
  {
    "Workspace": "workspace-id",
    "Ref": "team-inference",
    "Purpose": "provider",
    "Origin": "https://api.openai.com",
    "Backend": "vault",
    "Endpoint": "https://vault.example.org",
    "Mount": "kv",
    "Secret": "team/inference",
    "Field": "value",
    "TokenEnv": "STORE_VAULT_TOKEN"
  }
]
```

For `pnpm dev` and `pnpm exec turbo run dev:gateway`, export credentials under names beginning with `STORE_` and reference those names in `TokenEnv`, `AccessKeyEnv` and `SecretKeyEnv`. Only the gateway development tasks receive this prefix. When running the binary directly, you can choose other environment variable names.

Each entry needs `Workspace`, unique local `Ref`, `Purpose` (`provider` for reads or `delivery` for writes), `Backend` and store-local `Secret`. Set `TokenEnv` except for AWS without a session token. Additional fields depend on the backend.

An entry with the purpose `provider` also needs `Origin`. It approves the one provider origin that can receive the secret: the scheme, host and any port of the provider's base URL, without a path. For the base URL `https://api.openai.com/v1`, set `Origin` to `https://api.openai.com`. Write the port only if the base URL writes it. Plain HTTP is valid only for `localhost` or a loopback address. `credential.set` and `account.connect` refuse the reference for a provider on another origin, and the gateway checks the origin again before each read of the store. A `delivery` entry does not use `Origin`.

A missing or malformed `Origin` on any `provider` entry makes the entire registry invalid. Set the approved origin on every replica before restarting. The log message `provider secret reference refused` names the workspace, the credential and the reason. You do not need to save the credential again.

| Backend     | Required settings                                                                        |
| ----------- | ---------------------------------------------------------------------------------------- |
| `vault`     | HTTPS origin `Endpoint`, KV v2 `Mount` and `Field`. A write replaces the dedicated path. |
| `infisical` | HTTPS origin `Endpoint`, `Project`, `Environment` and optional absolute folder `Path`.   |
| `aws`       | `Region`, `AccessKeyEnv`, `SecretKeyEnv` and optional session `TokenEnv`.                |
| `google`    | Google Secret Manager `Project`.                                                         |
| `azure`     | Key Vault name in `Vault`.                                                               |

Under **Providers → Preset catalog**, search by provider name or ID. **Use preset** fills in a new provider's name, base URL, key requirement and allowed API paths. Review the paths and remove any you do not need. Loopback addresses refer to the Gateway host. Select **Self-hosted provider** only after verifying where requests are processed. For **Set up manually**, supply your deployment's settings.

For CLI setup, call `catalog.search` with a query such as `{"Query":"anthropic"}`. Check `References.Setup` and copy `BaseURL`, `RequiresKey`, `Operations` and, when present, `Auth`, `SessionHeader` and `ForwardUserAgent` into `provider.set` with a unique `Name`. Entries without `BaseURL` require manual setup. A listing's URL is for reference only.

Each preset with setup defaults also has these fields. Do not copy them into `provider.set`.

- `Kind` is `metered` for a key that pays per token or `subscription` for a key that draws from a plan with a fixed fee.
- `KeyURL` is the vendor's page where you create a key. A preset for a local server has none.
- `ModelsDevID` is the provider's ID at [models.dev](https://models.dev).
- `Service` joins presets that accept the same key. Register one provider for each of them and save the same key under each provider.

`Auth: bearer` sends the key as a bearer token for every operation instead of the native header, for example for an Anthropic-compatible endpoint that documents only `Authorization`. `SessionHeader: x-opencode-session` sends a stable opaque ID for each conversation, because OpenCode Go rejects inference requests without it. The gateway derives the ID from the [session of the request](#session-affinity) or, without a session, from the first user message. The ID discloses neither value and does not affect routing. A provider with a base URL at `opencode.ai` uses this header even without the setting. `ForwardUserAgent` sends the client's own `User-Agent` to the provider, or `delino-gateway` when the client sends none. By default, the gateway does not disclose the client's `User-Agent`.

### Subscription plans

Connect only your own plans, and do not share them with other people. Read the page in `References.Policy` before you connect a plan. The vendor can change its rules or suspend an account that does not follow them.

| Preset                                       | Protocols                  | Rules to know                                                                                                          |
| -------------------------------------------- | -------------------------- | ---------------------------------------------------------------------------------------------------------------------- |
| `opencode-go`, `opencode-go-anthropic`       | Chat, Responses, Messages  | Send typical coding agent traffic. Each conversation needs a session ID and the client's own `User-Agent`.             |
| `minimax-m-plan`, `minimax-m-plan-anthropic` | Chat, Responses, Messages  | For individual, interactive use in tools that support the OpenAI or Anthropic protocol. Do not share the key.          |
| `kimi-code`, `kimi-code-cn` (China)          | Chat, Responses, Messages  | For interactive use only. Do not change the client's `User-Agent` and do not give other people access through a proxy. |
| `synthetic`, `synthetic-anthropic`           | Chat, Embeddings, Messages | Do not share the account.                                                                                              |
| `stepfun-step-plan`                          | Chat, Messages             | For coding tools and agents. DeepSeek models have a separate monthly share.                                            |
| `ollama-cloud`                               | Chat, Responses, Messages  | Do not create several accounts to avoid a limit.                                                                       |

The catalog has no presets for the GLM Coding Plan of [Z.AI](https://docs.z.ai/devpack/tool/others) and for the Coding Plan and Token Plan of [Alibaba Cloud](https://www.alibabacloud.com/help/en/model-studio/more-tools), because these vendors allow the plans only in the tools that they list or prohibit custom applications.

The console adds providers under new names only. The `provider.set` operation replaces the full provider configuration by default. Include all operations, key requirements and limits when replacing it. Set `CreateOnly` to `true` to reject an existing name.

Call `credential.set` with `Name, Provider` and either `Ref` or a secret supplied privately in `Secret`. Optional `Users, Keys, Models, Limits` restrict use. Use `Account` to identify an upstream account and `QuotaGroup` for shared capacity. Set `OwnAccount` to `true` only for [your own account](#pools-of-your-own-accounts). Without it, every permitted key of the workspace can use the credential. Inspect `credential.list` for refresh status. The gateway checks references at dispatch. A failed refresh removes the credential from consideration. Rotate by setting the same name on the same provider. `credential.revoke` removes dependent routes. Rebind them explicitly after replacement.

### Pools of your own accounts

A pool joins several upstream accounts that belong to you, for example two subscriptions. An alias route names the pool, and the gateway selects an account for each session. When you add an account to the pool, it serves every alias that uses the pool, so you do not need a route for the account.

An account in a pool must be your own. Set `OwnAccount` to `true` only if both statements are correct:

- The upstream account belongs to you.
- The provider's terms allow you to use the account through a gateway.

The gateway records the time and the caller of this statement. An owned account serves only your virtual keys and the virtual keys of service accounts that you created. No one else can use it, not even administrators or the installation owner. They can see its status and revoke it.

#### Connect accounts

You need the `manage_keys` permission for `account.connect` and `pool.set`, `manage` for `alias.set`, and `manage` and `use` for `key.issue`.

1. Find the service with `catalog.search`, for example `{"Query":"opencode"}`. Read the page in `References.Policy`.
2. Connect the account. The command opens the page where you create the key, reads the key without showing it and checks it.

   ```sh
   delino-gateway account connect opencode-go --name go-1 --pool plans --open
   ```

   On a computer without a terminal session, for example when an AI agent runs the command, a one-time local page asks for the key. The agent does not see it. The [command reference](../../cmds/delino-gateway/README.md#connect-your-own-ai-accounts) describes the other ways to supply the key, how to import several accounts and the OpenRouter sign-in.

   A program can also call `account.connect` directly:

   ```bash
   read -rs provider_key
   printf '%s' "$provider_key" |
     jq -Rs '{Service:"opencode-go",Name:"go-1",Pool:"plans",OwnAccount:true,Secret:.}' |
     delino-gateway rpc account.connect --input -
   unset provider_key
   ```

   The call creates the missing providers of the service, saves the key once for all its API formats and adds the account to the pool. If any part fails, nothing changes.

3. Repeat step 2 with a different `Name` for each account. A `metered` service gets tier 1, so it serves only when no subscription can. Set `Tier` to select a different tier.
4. Route an alias to the pool and issue a key.

   ```bash
   printf '%s\n' '{"Name":"coding","Routes":[{"Pool":"plans","Model":"glm-5.3"}]}' |
     delino-gateway rpc alias.set --input -
   delino-gateway rpc key.issue --json
   ```

5. Check the accounts with `pool.list` and [`account.usage`](#plan-windows-and-usage). Check the selected account of a request with `simulate`. `Choices` lists the accounts in order, with the reason.

In the console, **Accounts** connects a subscription and edits a pool. In the alias form, select **Account pool** in **Route to** to use a pool. Run `delino-gateway account status` to see what an account needs. To replace an account's key and end its block, select **Reconnect**, run `delino-gateway account reconnect NAME` or call `account.connect` again with the same `Name`. The account keeps its providers, even when another provider has the same base URL. For a provider without a preset, use `provider.set`, then `credential.set` with `OwnAccount: true`, then `pool.set`. If one key works at several API bases of the vendor, name the additional providers in `Endpoints` of `credential.set`. They must have the same host.

#### Pool settings

- `pool.set` replaces the complete pool. `Members` lists the credential names in `Key`, each with an optional `Tier`. A higher tier serves only when no account of a lower tier can. A session also returns from a higher tier on the first request that a lower tier can take. While a limit, a budget or a full execution slot prevents this, the session stays on its account.
- `Strategy` orders the accounts of a tier for a new session. `balanced` starts with the account that was used least recently. `ordered` uses the listed order. `reset_soonest` is the default. It prefers the account with the soonest reset of a [plan window](#plan-windows-and-usage) that has allowance. Accounts without a known window follow, by last use. An account with a used-up window comes last in its tier.
- `Models` maps a model name to the upstream IDs of different vendors, for example `{"glm":["glm-5.3","hf:zai-org/GLM-5.3"]}`. An account serves the first ID that its provider offers and has not retired. Without an entry, the route's model name is the upstream ID. If several providers of the account offer the model, the first one that the key may use, that is healthy and that is within its limits serves the request.
- A provider offers the models in its own index. Before the first `model.sync`, it offers the models that models.dev lists for it and the models that you add with `model.set`.
- A route with `Pool` accepts `Model`, `Priority`, `TimeoutSeconds`, `Context`, `Features` and prices. It has no `Provider`, `Key`, `Weight`, `KeyPriority`, `Region`, `Version` or `RetentionDays`. Routes before and after it keep their listed order. If a route also names an account in the pool directly, the gateway uses the first of the two routes that can serve the request. An alias with `LocalOnly` cannot use a pool.
- Sessions, blocks, `Retry-After`, grants and limits apply as for other routes. All API formats of one account share its quota and its block.

An alias can contain the pools of several people. Each person reaches only their own pool, and the routes without a pool serve the others.

`credential.revoke` removes the account from its pools. A pool without accounts stays, and its routes serve no requests. Only the owner can create or change a pool, including with `config.apply` and `config.rollback`. An administrator can remove a pool. `backup.restore` keeps the pools of other people as they are now. A pool that they removed after the backup does not return, and its routes stay removed.

#### Denials

`simulate` and `request.get` show why an account or a pool did not serve a request.

| Reason                      | Cause and correction                                                                                                                                                                                                                                                                                    |
| --------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `pool_owner_denied`         | The virtual key belongs to a different person than the pool.                                                                                                                                                                                                                                            |
| `account_owner_denied`      | The virtual key belongs to a different person than the account.                                                                                                                                                                                                                                         |
| `key_holder_denied`         | Another person received the token of the virtual key, or the holder is unknown. An administrator can issue, rotate or derive a key for you, but its token cannot use your accounts. Call `key.rotate` yourself.                                                                                         |
| `account_owner_unavailable` | The owner has no `use` permission in the workspace, or the owner's password was reset with a recovery ticket. After a reset, call `account.connect` or `credential.set` with `OwnAccount: true` again. The installation owner starts a recovery, so the gateway asks the person to confirm the account. |
| `model_not_offered`         | The provider does not list the model. Check `model.list`, run `model.sync` or add the upstream ID to `Models`.                                                                                                                                                                                          |
| `pool_without_accounts`     | The pool is empty.                                                                                                                                                                                                                                                                                      |

### Plan windows and usage

Open **Accounts** in the console or call `account.usage` to see your accounts and pools. For each account, it shows the status, the last use and, in `Details`, the plan windows, the fee, the renewal date and the value of your usage at list prices. A person with the `manage` permission also sees the other accounts of the workspace with their status, without `Details`. Only the owner of a pool sees its `NextReset` and `DepletedAt`. `credential.list` shows the same status in `AccountStatus`.

| `Status`            | Meaning                                                                                                                                                                              |
| ------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `active`            | The account can serve.                                                                                                                                                               |
| `waiting_for_reset` | A limit ends at the time in `Until`.                                                                                                                                                 |
| `exhausted`         | The account has no allowance left, and the vendor did not say when it resets. The gateway tries again at `Until`.                                                                    |
| `reconnect_needed`  | The vendor rejected the key, the key expired, a secret reference failed, or the account needs a new confirmation or the owner's access. Run `account reconnect NAME` with a new key. |
| `unknown`           | The account has not been used yet, and there is no vendor report.                                                                                                                    |

#### Describe a plan

`account.connect` saves the usage windows that the vendor documents. To compare the fee with your usage, add `Plan` with the tier and the start of a billing cycle or the next renewal date:

```bash
printf '%s\n' '{"Name":"go-1","Provider":"opencode-go","Plan":{"Name":"Go","CycleStart":"2030-01-15T00:00:00Z"}}' |
  delino-gateway rpc credential.set --input -
```

This call changes only the plan and needs no key. It keeps the running first-use windows. An empty `Plan` removes it. `ExpiresAt` stores the date when the provider key expires.

- `Name` selects a tier from `Plans` in `catalog.search`, which supplies the documented fee and windows. You can enter `FeeUSD` and `Windows` for any other plan. `FeeUSD` is the fee of one billing cycle. Set `CycleMonths` for a cycle that is longer than one month, and then enter `FeeUSD` yourself.
- A window has a `Kind` (`five_hour`, `daily`, `weekly` or `monthly`), an `Anchor` and an optional `LimitUSD` at list prices.
- `Anchor` is `first_use` for a window that starts with the first request after the previous window, `rolling` for a window that looks back, `calendar` for midnight, Monday or the first day of the month in `TimeZone` (default UTC), and `cycle` for a monthly window from the day of the billing cycle.

#### Official reports and estimates

`Source` shows where the data of a window comes from.

- `official`: The gateway reads the documented usage API of [OpenCode Go](https://opencode.ai/docs/console/go#usage) and [MiniMax M Plan](https://platform.minimax.io/docs/m-plan/usage-rules) with your key. It asks every 5 minutes while you use the account, every 30 minutes otherwise, and one minute after a refusal. When a report shows that the vendor refuses requests, the account is blocked until the reported reset. This applies even if you allow paid usage beyond the plan at the vendor. A report that shows allowance ends an earlier block if the vendor did not give a time for it. A report with allowance never ends a refusal that carries a provider-supplied time or a request-rate limit, even if a longer block from an earlier report temporarily covered that refusal. If a report fails, the account keeps its last status.
- `estimated`: For other plans, the gateway adds up your usage through this gateway since the start of the window at list prices and compares it with `LimitUSD`. It cannot see your usage in other tools. An estimate never blocks an account. It only affects the order in a pool and alerts. Without `LimitUSD`, `PercentUsed` is null.

`ListValueUSD` is your usage since `Since` at the prices in `model.list`. `Ratio` divides it by the fee. A charge that the vendor reports, for example zero for a plan, does not change the list value. Some plans have no list price, for example Kimi Code. Their requests count in `UnpricedRequests`. To measure them, set rates with `model.set`.

For a pool, `DepletedAt` projects when no account will have allowance left if you continue at the same rate. It is null if any window of an available account resets or a blocked account recovers before that, or if an account has no data. An account with a five-hour window therefore has a projection only for the time until that window resets. The projection starts at the last measurement, so it does not move while the vendor's usage API returns no new report. A time in the past means that the allowance should have ended already. If the accounts still serve one hour after the last measurement, such a time becomes null. While more than one account can serve, each of them also needs a `LimitUSD` for the window, because the gateway cannot compare the percentages of unknown allowances.

## Inference compatibility matrix

Use exactly one inference credential. The same credential in more than one header is accepted. Prefer a bearer token, `X-Api-Key` for Anthropic or `X-Goog-Api-Key` for Gemini. Keep keys out of URLs. Keep native request formats and use the workspace alias in the model field, URL or Realtime query. Set `DefaultAlias` to let POST `/v1/chat/completions`, `/v1/responses`, `/v1/embeddings`, `/v1/messages` and `/v1/audio/speech` omit the model. Without a default alias, these calls fail with `invalid_request`. A provider must explicitly permit the operation. The real-provider default permits only chat completions.

| Protocol         | Operations                                                                                                                                                  | Conditions                                                                                                                                                                                                                                                                                                                                                                              |
| ---------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| OpenAI text      | POST `/v1/chat/completions`, `/v1/responses`, `/v1/responses/input_tokens`, `/v1/embeddings`                                                                | Chat and Responses support SSE on streaming routes. Declare tools, structured output, reasoning and images when required. Counts use the native provider format.                                                                                                                                                                                                                        |
| OpenAI resources | GET `/v1/models`, `/v1/models/{id}`, `/v1/responses/{id}`, `/v1/responses/{id}/input_items`. DELETE `/v1/responses/{id}`. POST `/v1/responses/{id}/cancel`. | Use proxy IDs for stored responses and `previous_response_id`.                                                                                                                                                                                                                                                                                                                          |
| Anthropic        | POST `/v1/messages`, `/v1/messages/count_tokens`                                                                                                            | Preserve `Anthropic-Version` and `Anthropic-Beta` headers and the `beta` query parameter. Messages can stream and use tools.                                                                                                                                                                                                                                                            |
| Gemini           | POST `/v1/models/{model}:METHOD` or `/v1beta/models/{model}:METHOD`                                                                                         | Methods include `generateContent`, `streamGenerateContent`, `countTokens`, `embedContent`, `batchEmbedContents` and `predict`. `streamGenerateContent` returns a JSON array or SSE; see [Gemini streams](#gemini-streams). Use native generation and tool settings. A body `model` in `embedContent`, a batch item or `generateContentRequest` of `countTokens` must be `models/ALIAS`. |
| Images and audio | POST `/v1/images/generations`, `/v1/images/edits`, `/v1/audio/speech`, `/v1/audio/transcriptions`                                                           | JSON for generation and speech. Use multipart for transcription and JSON or multipart for edits. Confirm binary and streaming support before use.                                                                                                                                                                                                                                       |
| Realtime         | WebSocket upgrade on `/v1/realtime?model=ALIAS`                                                                                                             | Real upstream required. No Mock WebSocket. Recheck tool authorization in the executor.                                                                                                                                                                                                                                                                                                  |
| Files and Batch  | POST and GET `/v1/files` and `/v1/batches`. GET both by `/{id}`. GET `/v1/files/{id}/content`. DELETE `/v1/files/{id}`. POST `/v1/batches/{id}/cancel`.     | Upload multipart files. Use the proxy file ID for batch input and output downloads. A batch needs a file with the `batch` purpose that names one model. See [Batches](#batches).                                                                                                                                                                                                        |
| OpenRouter video | POST `/api/v1/videos`. GET `/api/v1/videos/models`, `/api/v1/videos/{id}`, `/api/v1/videos/{id}/content`.                                                   | Poll before download. `video.cancel` with `ID, Key` records a request. Upstream cancellation may be unsupported. Confirm status and charges separately.                                                                                                                                                                                                                                 |
| Specialized      | POST `/v1/rerank`, `/v1/moderations`, `/v1/ocr`, `/v1/search`                                                                                               | Use the corresponding Cohere, OpenAI, Mistral or LiteLLM-style search payload.                                                                                                                                                                                                                                                                                                          |

The matrix lists recognized paths. Use only verified upstream combinations. Delino Gateway checks top-level parameters and forwards supported native formats. It cannot translate arbitrary vendor fields. Unary responses are limited to 64 MiB, SSE events to 8 MiB and Realtime frames to 16 MiB. Protected SSE can buffer up to 8 MiB until the last fragment. Policies that require inspection block multipart, speech, content downloads and Realtime calls. Tool checks apply to Anthropic `mcp_tool_use` blocks as they do to other tool calls, with the tool type `mcp`. A policy with content rules also blocks audio output of other calls, because the gateway cannot examine audio. A policy with only tool checks keeps audio output. The gateway never executes a proposed tool. The executor must authorize every action independently.

Files and video bytes stay with the provider. Keep the authorized workspace, key and upstream account available for later access. Expiry or deletion ends access. The gateway cannot restore originals. Listings filter one provider page at a time.

### Gemini streams

`POST /v1/models/{model}:streamGenerateContent` and `/v1beta/models/{model}:streamGenerateContent` return one JSON array by default, or server-sent events with `alt=sse`. The gateway accepts only `json`, `json;enum-encoding=int` and `sse` for the `alt` and `$alt` query parameters. Other values, including the documented `proto` and `media` forms, return HTTP 400 `invalid_request` before the request reaches a provider. With `enum-encoding=int`, response enum values are numbers; the gateway accepts names and numbers for finish and block reasons.

The gateway reads streaming usage from the final cumulative `usageMetadata` summary of a JSON array when the array ends with a finish or block reason and has no error element. A priced stream that reports no readable usage stays `Unsettled` and keeps its reservation until you [reconcile it](#incident-response). `toolUsePromptTokenCount` counts as input, and the summary must agree with `totalTokenCount`; a mismatch is unknown usage. A JSON array without a finish or block reason, or with an error element, is an uncertain attempt and keeps its idempotency claim until you reconcile it.

### Service tiers

The gateway accepts an omitted or `null` `service_tier` on `/v1/chat/completions`, `/v1/responses` and `/v1/messages`. Chat Completions and Responses also accept `auto`, `default`, `flex` and `on_demand`. Messages also accepts `auto` and `standard_only`. The gateway forwards accepted values unchanged.

Route rates do not price separate service tiers. Any other value, including `fast` and `priority`, returns HTTP 400 `invalid_request` before the request reaches a provider. If your client sends either value, turn off fast mode. When the request leaves the choice of tier to the provider, check the upstream account's default tier against your route rates.

### Background responses

When a priced background `POST /v1/responses` returns without usage, the gateway releases the concurrency slot and keeps the create's reservation and idempotency claim. This applies to `background: true`, including streaming creates, and unary results that say `queued` or `in_progress`. The create shows `Unsettled` in `request.get`.

Retrieve or cancel the response through the gateway using its proxy ID. A spending cap does not block these operations on a pending response. The first usable usage report settles the create at its original rates. The retrieval or cancellation has no charge, even if interrupted. If the response ends without usable usage or you lose access, [reconcile the create request](#incident-response). A later read then has no charge. The gateway does not poll on its own.

### Batches

The provider runs the model that each line of a batch input file names, so the gateway checks that file:

- Upload it with the `batch` purpose. Every line must be a request with `url` and `body`, and every `body.model` must be the same provider model ID. Write field names such as `messages` and `max_tokens` in their documented letter case. Other files are refused as `invalid_request`.
- Include the input inline. The gateway checks every request body for stored provider references before it sends the file. An `invalid_request` response names the line to fix. Upload a previously staged file again to apply this check before creating a batch.
- Create the batch without `model`. The gateway checks the file's model against the grants of the key and needs token rates for it, from a route or the model catalog of the file's provider. `AllowUnknownPrice` does not apply. Files that you uploaded before the gateway checked batch input must be uploaded again.
- Uploads, creates and status reads still use the routes of `DefaultAlias`. The key must be able to use that alias and the model in the file.
- The create reserves the estimate of the whole file against every limit, including token limits, and holds no concurrency while the batch runs. A line with a `cache_control` field reserves its input as cache writes of the lifetime that it asks for, as [estimates](#token-prices) do. The reserved cost also includes half a micro-USD for each line for rounding. A file that you uploaded before the gateway kept cache lifetimes reserves all its input as 1-hour writes when they cost more than ordinary input. Upload the file again to reserve by the lifetimes of its lines. The request has `Unsettled` set to true. The remaining tokens that the provider reports for its rate limit do not stop a batch, because the provider counts batch tokens apart. The remaining requests still apply.
- Read the batch, or list batches, through the gateway after it ends. The first such read records the usage that the provider reports for the key and the file's model, at your rates when the batch was created. A provider batch discount is not applied. The gateway does not poll in the background.
- A token summary can omit images and audio. The gateway takes these quantities from the file only when every request completed. If a batch ran only in part and the summary omits them, [reconcile the request](#incident-response).
- A final batch that completed no request releases the reservation. If a final batch reports no usage otherwise, or nobody reads it while you have access, [reconcile the request](#incident-response).

### Coding agents

`delino-gateway setup` configures Claude Code, Codex and OpenCode for an alias. See the [command reference](../../cmds/delino-gateway/README.md#connect-a-coding-agent). Prepare the alias and the workspace first.

| Client      | Operation                                                      | Notes                                                                                                                                                                                  |
| ----------- | -------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Claude Code | POST `/v1/messages` and optionally `/v1/messages/count_tokens` | Sends `beta=true`, `context_management` and the key in two headers. Without the count operation it estimates the context. Use a Claude model with adaptive thinking behind the alias.  |
| Codex       | POST `/v1/responses`                                           | Sends `client_metadata` to the provider. It also requests `/v1/models` as a model catalog. The gateway rejects that request, and Codex continues with fallback metadata for the alias. |
| OpenCode 2  | POST `/v1/chat/completions`                                    | Uses the OpenAI-compatible runtime.                                                                                                                                                    |

- Allow the operation on the provider. Declare `streaming`, `tools`, `reasoning`, `structured_outputs` and, for screenshots, `images` in the features of the route when the model supports them.
- Set `TimeoutSeconds` in the workspace configuration and on the route above the duration of a long answer, for example 1800. Each defaults to 120 seconds, and the shorter one also ends a stream in progress.
- `GET /v1/models` returns a provider's list, not the aliases of the workspace. Do not enable model discovery in the client.
- The gateway replaces the body of a provider error. A client therefore cannot fix a request that asks for a capability that the provider lacks. Select a model that supports the request.

### AI agents that operate the gateway

An AI agent can operate the gateway for you in three ways:

- The [MCP server](../../cmds/delino-gateway/README.md#let-an-ai-agent-operate-the-gateway) `delino mcp` offers tasks, such as finding out why requests fail or connecting an account. Register it with `delino mcp install CLIENT`. `--allow read` is the default.
- The agent skill from `delino-gateway skill install CLIENT` describes the usual procedures and what always needs you.
- [`action.describe`](#discover-actions-and-correct-inputs) returns the schema of every management action for other programs.

`GET /llms.txt` on the gateway tells an agent about these options and links to the documentation. It needs no sign-in and contains nothing about your installation.

Before you give an agent access, consider these limits:

- Use the lowest `--allow` level, and a service account with only the permissions that the agent needs. The level limits only the MCP server. An agent that can run commands as your user can also use your saved login.
- The account's owner must state that the account is their own. Do not let an agent do this without your instruction.
- If the client cannot show a dialog, the approval depends on the agent showing you the preview. Use the client's permission prompts for the tools that change something.
- An owned account serves a virtual key only if its token went to the owner. A service account counts as the person who created it.

### Request metadata and retries

Use `X-Delino-Gateway-Session` for provider affinity, `X-Delino-Gateway-Task` for selection rules, `X-Delino-Gateway-Run` for a run and `X-Delino-Gateway-Priority` for a granted class. Only trusted callers may send `X-Delino-Gateway-Customer`. Use `X-Delino-Gateway-Tags` for a JSON object of string cost labels. Keep personal and secret data out of these fields.

#### Session affinity

A session stays on the provider account that served it last, so that the provider can reuse its prompt cache. If that account cannot serve a request, the gateway uses another permitted route and the session moves to the account that succeeds. A routing rule that selects another model keeps the account when it has a route for that model. An account in a pool also keeps its session when another of its providers serves the same model under a different upstream ID. An affinity ends after 24 hours without a successful request. Affinity never bypasses a grant, limit or cooldown.

Without `X-Delino-Gateway-Session`, the gateway uses the first of these identifiers:

| Client                | Identifier                                                                     |
| --------------------- | ------------------------------------------------------------------------------ |
| Claude Code           | `X-Claude-Code-Session-Id` header                                              |
| OpenCode              | `X-OpenCode-Session` header                                                    |
| Codex                 | `Session-Id` or `Session_id` header                                            |
| Claude Code           | `session_id` in the JSON string of `metadata.user_id` in a `/v1/messages` body |
| Codex, OpenAI clients | `prompt_cache_key` in a `/v1/responses` or `/v1/chat/completions` body         |

A plain `metadata.user_id` names a person and does not select a session. The gateway ignores an identifier longer than 512 bytes and a client header with more than one value. Sessions are separate for each workspace, virtual key and alias. The gateway stores only a hash of the identifier and does not log it.

The gateway does not forward these headers. A provider with a `SessionHeader`, or at `opencode.ai`, gets a pseudonym of the session instead, which is different for each account. No other provider receives a session header. Identifiers in the request body stay in the forwarded body.

Use a unique `Idempotency-Key` for a logical request. Reusing it for a different payload causes a conflict. The default retention after completion is 24 hours across APIs. Pending or uncertain work can outlive that period. A repeated request can report status or an unavailable result if no permitted copy exists. Do not replay a disconnected stream or an ambiguous submission. A stream that closes before the final event of its API, including an image or audio stream, is uncertain. Check the original Request ID before deciding whether a new request is safe.

A completed stream without a usage summary does not settle at the estimate. Unless the route is free, the request has `Unsettled` set to true and keeps its reservation until you [reconcile it](#incident-response). Chat completion clients must send `"stream_options": {"include_usage": true}`, because the gateway does not change the request. This includes a Gemini `streamGenerateContent` response that arrives as one JSON array without a readable final usage summary. The gateway does not read usage from Realtime frames. A normally closed Realtime session on a priced route releases its concurrency slot and keeps its reservation until you reconcile the verified provider charge. A rejected client WebSocket upgrade releases its reservation and returns the upgrade error.

Read `X-Request-ID`, `X-Delino-Gateway-Code`, `X-Delino-Gateway-Retryable` and any `Retry-After` on native errors. Automatic fallback stops after downstream commitment, including a stream comment. A keepalive does not restart the first-output timer.

The gateway tries the other permitted routes of the alias in the same request after a connection failure, 401, 402, 403, 429 or 5xx from the provider. After 401, 402, 403 or an exhausted 429, it never uses the same credential again for that request. After another 429 or a 5xx, it can use a different model on the same credential. It does not retry other 4xx errors. A request that refers to a stored response, file, batch or video stays on the account that owns it.

The `RPM` and `TPM` limits of a provider and of a credential count each attempt that the gateway starts to send, for one minute. This includes an attempt that fails before a fallback, with its estimated tokens. Limits of a workspace, customer or key count a request once, even when it uses more than one route. An attempt that stops before the gateway sends it, for example because a secret cannot be read, does not count against the provider or the credential that a fallback leaves.

If every permitted route fails, the response has the status that helps the client most: a rate limit, then an outage, then an exhausted account, then a denial, then a rejected credential. For a rate limit or an exhausted account, `Retry-After` gives the seconds until the first route recovers. A request also answers 429 `rate_limit` with `Retry-After`, without a provider call, while every route that permits it waits for such a limit. The code `credential_exhausted` means that the provider account has no balance, quota or subscription. `budget_exhausted` is a limit that you set in the gateway.

## Workspace configuration and migration

Read `config.get` first. A configuration replaces the full workspace document. Use one YAML mapping of at most 1 MiB. Do not use anchors, duplicate names or embedded secrets. Field names reject duplicates that differ only in case, while operator-chosen map keys (`Providers`, `Aliases`, `Keys`, `Customers`, `Pools`, `Pools.<name>.Models` and `Queue.Priorities`) reject only identical keys. Rollback applies the same rules. Keep secret values and access tokens out of version control. The gateway rejects fields named like secrets, such as `password` or `api_key`, and a provider `BaseURL` with a user name, query or fragment. It reads names, guard patterns and other text in the configuration as data. You can name an alias `token` or match URLs with a pattern such as `https?://\S+`. In this minimal example, `Amount` represents USD 10 in micro-USD.

```yaml
Providers:
  demo:
    Name: demo
    Mock: true
Aliases:
  coding:
    Name: coding
    Routes:
      - Provider: demo
        Model: demo-v1
        Context: 8192
        Free: true
DefaultAlias: coding
Policy:
  Limits:
    RPM: 60
    Concurrency: 4
    Windows:
      - Period: daily
        Amount: 10000000
        Reset: "00:00"
        TimeZone: UTC
        Action: block
        Thresholds: [80, 100]
Queue:
  Enabled: true
  Depth: 20
  MaxWaitSeconds: 10
```

For LiteLLM, remove embedded keys from your local copy and run the following command. The importer discards embedded credentials and returns proposed routes and warnings. It preserves `model_list[].model_name` as the alias. Review conflicts, unsupported options and fallback order. Correct or exclude each affected route. Register the credentials independently and translate accepted routes into the workspace document.

```sh
jq -Rs '{YAML:.}' < "config.yaml" | delino-gateway rpc config.import --input - --json
```

Run a preview and review every changed path. Apply only the reviewed file with its confirmation. If the current configuration has changed since the preview, you need a new one.

```bash
preview="$(jq -Rs '{YAML:.}' < "workspace.yaml" | delino-gateway rpc config.preview --input - --json)"
printf '%s\n' "$preview" | jq '.Changes'
```

```bash
confirmation="$(printf '%s\n' "$preview" | jq -er '.Confirmation')"
jq -Rs --arg confirm "$confirmation" '{YAML:.,Confirmation:$confirm}' < "workspace.yaml" |
  delino-gateway rpc config.apply --input -
```

Use `config.history` for recorded revisions. Pass `Version` to `config.rollback` to preview a previous revision. Repeat with its `Confirmation` to activate it after validation. Applying, rolling back and restoring require both management and credential management permissions.

### Fields and defaults

- `Providers` and `Aliases` use names as keys. Each `Name` must match its map key. For real providers, configure an HTTPS `BaseURL`, `RequiresKey` and explicit `Operations` using the path patterns in the matrix. Plain HTTP is accepted only for `localhost` or a loopback IP address, including for `model.sync` and health probes. Use `Local` only for verified local providers. A Mock provider has no URL or key. Optional ordered `Steps` take `Status` (200–599), `Body`, SSE `Chunks`, `ContentType`, nonnegative `Delay` in nanoseconds and `Ambiguous`. Use synthetic data only.
- Each alias needs `Routes`. Keep Mock and real routes separate. Set `LocalOnly` to restrict routes to local models. Choose `Strategy` from `priority` (default), `cost`, `latency` or `availability`. Optional `Rules` select a `Model` by `Task`, `Keywords` or `MinComplexity`. Give each rule a unique `Name`.
- Each route needs `Model` and either `Provider` or the name of an [account pool](#pools-of-your-own-accounts) in `Pool`. Set `Key` to the credential name for authenticated providers. Supply `Version`, `Region`, `RetentionDays`, token `Context` and verified `Features` such as `tools`, `streaming`, `images`, `structured_outputs` and `reasoning`. Use nonnegative `Priority`, `KeyPriority` and `Weight`. Lower priority numbers run first. Specify fallback routes in the same array.
- Supply nonnegative decimal strings for `InputUSD`, `OutputUSD`, `CachedUSD` (cache reads), `CacheWriteUSD` and `ReasoningUSD` per token, plus `ImageUSD`, `AudioSecondUSD` and `VideoSecondUSD` when applicable. Mark verified free routes with `Free: true`. Missing rates can mean unknown cost. Text estimates default to 4 bytes per token (`BytesPerToken`, 1–1024) and up to 256 expected output tokens (`ExpectedOutput`), subject to the request cap. Estimates differ from native counts. Leave `AllowUnknownPrice` and `AllowUnverified` false unless an administrator accepts and reconciles the risk. See [Token prices](#token-prices) for cache rates and price tiers.
- `Pools` uses names as keys. A document cannot add or change another person's pool. See [pool settings](#pool-settings).
- `Policy` controls the workspace. Add policies under `Keys` and `Customers` by ID. `Access` includes `Providers`, resolved `Models`, `Regions`, `CIDRs`, `MaxRetentionDays` and `LocalOnly`. Omitted lists add no restriction. Empty lists deny all. Set `TrustedCustomer` only for an authorized calling key. Inspect the combined rules with `policy.get`. Use `policy.set` with a full policy, specifying `Key` or `Customer` when applicable.
- `Limits` fields `RPM`, `TPM`, `Concurrency`, `Requests`, `Tokens` and `Budget` are nonnegative. Zero disables the scalar limit. A window with zero `Amount` explicitly sets a zero balance. Use one window each for `daily`, `weekly` and `monthly`, with a 24-hour reset time, IANA time zone, `warn` or `block` and optional integer percentage thresholds from 1 to 100. Weeks start Monday.
- `Queue` is off by default. Enabling it requires positive depth and wait. The gateway waits up to one second between admission checks, so it may take up to one second to notice available capacity or an expired queue ticket. Map class names to integer ranks in `Queue.Priorities` and grant names in the key policy's `Priorities` list. Higher ranks run first, equal ranks in arrival order. Unspecified priority has rank zero. A [fallback](#request-metadata-and-retries) also yields capacity that it does not already hold to waiting requests of a higher or equal rank. It does not wait and skips such a route.
- `Guard.Rules` take `ID`, a regular expression in `Pattern` and `Action` equal to `mask` or `block`. Rules match tool call `arguments` and `partial_json` that are JSON documents with their `\u` and `\/` escapes read as characters. Quotes, backslashes and control characters stay escaped, for example as `\"` or `\n`. A masked document keeps this spelling. Arguments that are JSON values, such as Anthropic `input` and Gemini `args`, get the same decisions as encoded arguments. Rules also match each key, value, number and literal on its own, so `^secret$` matches a value `secret`. A pattern such as `sk-\S+` can reach past the quotes of a value and then blocks the call. Exclude quotes, for example with `sk-[A-Za-z0-9_-]+`, to mask only the value. A mask that would leave the document undecodable blocks the call, as does every mask over a document with duplicate keys or more than 128 nesting levels. Use `AllowNames`, `DenyNames`, `AllowTypes` and `DenyTypes` for case-sensitive tool checks. A Gemini built-in tool is one tool in both spellings that Gemini accepts, for example `googleSearch` and `google_search`: a list entry in either spelling applies to both, and events use the first spelling. Code that Gemini executes counts as `codeExecution`. The `web_search_options` field of a Chat Completions request is checked as a tool with the name and type `web_search`.
- For Gemini server-side `toolCall` parts in request history and responses, use `googleSearch`, `urlContext`, `googleMaps`, `fileSearch` or `mediaProcessing` in Guard name or type lists. Use `googleSearch` for both web and image search, and use either the lowerCamelCase or snake_case spelling in the lists. With a tool list active, the gateway rejects a call whose type it cannot verify. A content rule that matches that type also blocks the call, including a mask rule.
- For Anthropic built-in tools, use `web_search`, `web_fetch`, `code_execution`, `tool_search_tool_regex` or `tool_search_tool_bm25` in a Guard name or type list. A dated entry such as `web_search_20250305` applies to every version of the same tool. These lists also check `server_tool_use` blocks. Both `bash_code_execution` and `text_editor_code_execution` count as `code_execution`. Tool list events use the undated name. `Guard.Rules` match the tool fields as received. Client function names keep their exact spelling.
- For OpenAI built-in tools, use `web_search` or `computer` in a Guard name or type list. `web_search_preview`, `web_search_preview_YYYY_MM_DD` and `web_search_YYYY_MM_DD` are spellings of `web_search`. The preview type `computer_use_preview` and the compatibility selector `computer_use` count as `computer`. A list entry in any of these spellings applies to the same built-in tool in requests and responses. Guard checks each tool in a `tool_choice` of type `allowed_tools` and in a Responses input-items page. A deny entry blocks the request before dispatch or withholds a denied response. Tool list events use the canonical name. Client-defined tools keep their exact names.
- `TimeoutSeconds` defaults to 120 for the request. A route can specify its own timeout within that deadline. `FirstSeconds` and `IdleSeconds` default to zero (disabled). Set positive `ResourceSeconds` to shorten resource access. Upstream resource expiry still applies. A batch's `expires_at` is its processing deadline, so you can still read the batch after that time while the provider serves it and your grants allow access.
- Response caching is off by default. Enable `StoreResults` only with permission, positive `CacheSeconds` and an explicit model version. Limit retention to eligible non-streaming chat and embedding results. Use `cache.invalidate` to remove cached results. The gateway skips caching responses from requests that were already in flight when you invalidated the cache.
- Shadow is off by default. Authorize a specific `ShadowAlias` and `ShadowPercent` from 1 to 100 for eligible chat calls. These extra calls can incur charges. Use `shadow.compare` with optional RFC 3339 `From` and `To` values. For an intentional comparison, `playground` needs a virtual `Token`, `Models` (1–16 aliases), `Text` and `Confirm: true`. Each real call can cost money.
- In a Realtime session, `IdleSeconds` ends the session only when neither side sends a frame for that long, and `FirstSeconds` limits the wait for the provider's first frame. These deadlines and the request timeout end an established session with `timeout` and an uncertain outcome.

### Token prices

A route and a catalog model use the same token rates. The route's rates win. A route that sets `InputUSD` also keeps its own cache rates and tiers, because the catalog cache rates belong to the catalog input rate. A route that sets `OutputUSD`, `CachedUSD` or `CacheWriteUSD` keeps that rate in every catalog tier.

- **Cache reads and writes.** `CachedUSD` prices cache reads and `CacheWriteUSD` prices cache writes. Without `CachedUSD`, cache reads use the input rate. The gateway reads cache writes from `cache_creation_input_tokens` (Anthropic) and from `cache_write_tokens` or `cache_creation_input_tokens` in the input token details (OpenAI, OpenRouter and compatible providers). `usage.get` and `usage.list` report them as `CacheWrite`. Writes in the input token details use `CacheWriteUSD`, or the input rate without it.
- **Anthropic cache lifetimes.** For `cache_creation_input_tokens` beside `input_tokens`, the gateway reads the lifetime of each write from `cache_creation`. A write without a reported lifetime is a 5-minute write. A 5-minute write costs `CacheWriteUSD`, or 1.25 times the input rate without it. A 1-hour write costs 2 times the input rate, or `CacheWriteUSD` when that is higher. A `CacheWriteUSD` of `0` makes all writes free. These rules also apply to an Anthropic-compatible provider that reports these fields, so set `CacheWriteUSD` when it charges another price. Usage records with these writes also have `CacheWrite5m` and `CacheWrite1h`. Records that were settled before the upgrade keep their amounts.
- **Tiers.** `Tiers` lists objects with `AboveInput` and the `InputUSD`, `OutputUSD`, `CachedUSD` and `CacheWriteUSD` that apply above it. Use ascending positive thresholds, at most 16. When a request's input, including cache reads and writes, exceeds `AboveInput`, the rates of the highest such tier apply to all tokens of that request. A tier with an input rate but no cache rate prices cache tokens at its input rate. A tier without `InputUSD` or `OutputUSD` keeps the ordinary rate for that side.
- **Estimates.** An estimate selects the tier from its estimated input. When a cache write costs more than ordinary input, the estimate assumes that the provider writes all input to its cache. For a request with a `cache_control` field, the estimate uses the write rate of the longest lifetime that the request asks for. The reservation is released on settlement.

In this example, a request with more than 200,000 input tokens uses the higher rates for all of its tokens.

```yaml
InputUSD: "0.000002"
OutputUSD: "0.000012"
CachedUSD: "0.0000002"
Tiers:
  - AboveInput: 200000
    InputUSD: "0.000004"
    OutputUSD: "0.000018"
    CachedUSD: "0.0000004"
```

### Model catalog values

The catalog combines three sources. For each field, a `manual` value wins over a `provider` value, and a `provider` value wins over a `models.dev` value.

- `manual`: `model.set` with `Provider, ID` sets `InputUSD`, `OutputUSD`, `CachedUSD`, `CacheWriteUSD`, `Tiers`, `Context`, `Features`, `RetiresAt`, `Deprecated` and `Replacement`. A manual value stays in force when another source reports a different value.
- `provider`: The provider's own model index. The gateway reads it once a day and within seconds of a new credential, if the provider's `Operations` include `/v1/models`. Call `model.sync` to read it immediately.
- `models.dev`: The public catalog at [models.dev](https://models.dev) adds prices, cache rates, tiers, context limits, features and the deprecation status. The gateway uses it only for a provider whose `BaseURL` matches a preset with a `ModelsDevID`. The provider's name has no effect.

When an index row reports image input but omits `supported_parameters`, it reports the `images` feature only. The gateway keeps other `models.dev` features for that model and adds `images`. Rows with `supported_parameters` keep the provider's complete feature list. A route's own `Features` still decides that route's capabilities.

`Fields` in `model.list` names the source and the refresh time of each value. `Hidden` shows the latest values of a source that a higher source or a pending review holds back.

To return to the value of the next source, name the field in `Clear`. For example, `{"Provider":"primary","ID":"model","Clear":["InputUSD"]}` removes the manual input rate and restores the latest provider value immediately. A field without another source becomes unknown. Cache rates and tiers always come from the source of the input rate or from a higher one. A manual `InputUSD` therefore also replaces the provider's cache rates and the input side of its tiers. Any other manual rate also replaces the rate of the same kind in the tiers. Set these rates together. The price history keeps the last 100 changes of the rates in force.

A provider's index decides which models exist. Without an index, `model.list` shows the models that models.dev lists for the provider. After a successful `model.sync`, models.dev adds facts only to models in the index. A deprecated model is one that the provider's public API no longer serves, according to models.dev. The status does not stop a route.

#### Scheduled updates

One replica downloads the models.dev catalog at most once a day for the installation and shares it through PostgreSQL. The request is conditional and contains no information about your installation, workspaces, models or usage. If a download fails or contains invalid data, the last good data stays in use. The gateway retries after 15 minutes and doubles the delay after each failure, up to one day. Each release also contains a snapshot for installations without internet access. Set `MODELS_DEV_URL` to an HTTPS mirror of the same document, or to `off` to stop the download. The gateway does not follow redirects. The snapshot stays in use in both cases.

The scheduled `model.sync` never uses a shared credential with `Users` or `Keys` restrictions. It can use an [owned account](#pools-of-your-own-accounts) while its owner has access to the workspace. A manual `model.sync` with an owned account works only for its owner. A provider that has only restricted credentials needs a manual `model.sync`. A scheduled failure keeps the last index and does not make models stale. A failed manual `model.sync` does. The audit log records scheduled runs with the actor `scheduler`.

#### Price reviews

A sync applies a first price immediately. It does not apply a change that sets a nonzero rate to zero or that raises or lowers a rate by more than a factor of 4. The current price stays in force, and the change waits for a decision. This rule covers the input, output, cache-read and cache-write rates, including above each tier threshold. For this comparison, a missing cache rate counts as the input rate. The end of a zero price applies immediately.

Call `model.review` with an optional `Provider` to list the changes with the current and proposed rates, the source and the time. In the console, **Models** shows the same list above the catalog. Then call `model.resolve` with `Provider`, `ID`, the `Proposal` from the list and a `Decision`:

- `accept` applies the proposed rates.
- `keep` keeps the current rates. The gateway asks again only when the proposed rates change. Set `All` in `model.review` to include kept prices.

If the proposal changed after you read it, `model.resolve` fails with `conflict`. Read the list again. A manual edit of any rate or tier applies immediately. It also ends the review of the rates that it replaces. If you clear it while the change still waits, the rate from before the change returns.

#### Zero prices

The gateway never marks a route as `Free` because a catalog price is zero. For a `subscription` preset, a zero price from models.dev is a known rate of zero. Requests run without `AllowUnknownPrice`, record a cost of zero and still count toward token and request limits. For a `metered` preset, a first price of zero from models.dev can also mean that the price is missing. The rates stay unknown, and requests stay blocked. After you verify that the model is free, set `Free` on the route or set zero rates with `model.set`.

## Model retirement

Run `model.retirements` with `Days` from 0 to 3650 (default 0) and an optional `Provider`. The result includes past retirements and announced dates through the selected horizon. Inspect the workspace's primary and fallback aliases, the suggested replacement's catalog fields and price history, and the last 30 days of retained activity. `AttemptedRequests` counts each request once for each model it attempted. `Usage` shows the charges attributed to the model. Shorter retention can reduce either count.

`RecentKeys` includes historical logical keys, even after revocation. `PotentialKeys` identifies active virtual keys whose current static grants permit a configured route. Run `simulate` to check a particular request before switching an alias. Use `model.compare` with a `Models` array of 2–32 objects containing `Provider` and `ID`. Configure a retirement alert to warn users in advance.

## Incident response

1. **Find the decision.** Use `request.get` with `ID` to inspect attempts, selected credentials, outcomes, timing and estimates. Check `audit.list` for recent management changes. Verify membership, key expiry, parent grants and CIDRs before changing a policy.
2. **Investigate saturation.** Compare per-minute limits, active streams, key quotas and queue deadlines. Check `credential.list` and `model.status` before changing a route. For a stale catalog, verify upstream access and repeat `model.sync`. Check `model.review` for price changes that wait for a decision. Review `model.list`, `model.compare` and `model.retirements` before reassigning aliases. Unknown quota does not imply zero capacity.
3. **Check outages.** `Health.Failures` and `Health.Recoveries` default to 3 and 1. `KeyCooldown` defaults to one minute and is the base for [blocked credentials](#blocked-credentials) and for the wait before an unhealthy model gets a trial request. Set a positive `ProbeInterval` and explicitly allow `/v1/models` for compatible background probes. Both duration fields use nanoseconds. Probes never use a shared credential with `Users` or `Keys` restrictions. They can use an owned account.
4. **Reconcile charges.** Check `budget.alerts`, `usage.list` and `usage.get`. Group by `GroupBy` such as `provider`, `model`, `alias`, `customer`, `key`, `run` or `tag:project`. Reservations use expected cost. An overage can block later calls. Verify unsettled requests against provider records before calling `usage.reconcile` with `ID`, decimal string `ChargeUSD` and optional token counts `Input, Output`. The reconciled record keeps the customer, tags and price of the request. If dispatch attribution is missing, the gateway refuses to reconstruct the record and keeps the reservation. Never infer zero charge from a disconnect. Supply `billing.set` with `Account, From, To, Currency, MicroUSD` and optional `Provider`. Use USD and RFC 3339 times. Compare via `billing.get` for the same period. Investigate off-proxy traffic, missing rates and price changes. For automatic OpenAI statements, see [daily billing](#daily-billing). Enter other statements manually.
5. **Contain credential exposure.** Revoke the affected key, session, service token or role immediately. Rotate exposed upstream credentials at the provider. Inspect audit entries and outstanding calls. Reissue only the necessary grants. A blocked run can still incur charges until its runtime stops.

### Daily billing

To compare an OpenAI project with one workspace account, set `OPENAI_BILLING` on all replicas. The feature is off by default. Register the provider at `https://api.openai.com`. Use a dedicated project for the intended account. A workspace with billing access can see the entire project total, including off-proxy charges.

```json
[
  {
    "Workspace": "workspace-id",
    "Provider": "primary",
    "Account": "team",
    "Project": "proj_example",
    "TokenEnv": "STORE_OPENAI_ADMIN",
    "Days": 7,
    "IntervalMinutes": 120
  }
]
```

Set `TokenEnv` to the name of an environment variable with the `STORE_` prefix. Supply an OpenAI admin key through that variable. Keep this key separate from inference credentials. Set `Account` to the provider credential's account or, if absent, its name. Configure each workspace, provider and account combination once.

The gateway queries the [Costs API](https://platform.openai.com/docs/api-reference/usage/costs) for each of the last 1–31 complete UTC days. Set `IntervalMinutes` to the minimum time between attempts for each account and day (15–1440 minutes). The gateway tries new periods first. Among periods due for a refresh, it selects the one with the oldest attempt. Large backlogs or slow responses can delay a refresh. Keep at least one more day of usage than the selected range. Each day leaves the schedule after that range. Use `billing.get` with `Provider` set to `primary`, `Account` set to `primary/team`, `Currency` set to `USD` and consecutive UTC midnights for `From` and `To`. A positive delta means the provider reported a higher cost. Check unpriced usage and off-proxy activity before changing a charge.

`Sync.LastAttempt` shows the last scheduled attempt. `Sync.Failed` stays true until the attempt succeeds. Missing, incomplete or incompatible results preserve the last statement and its `LastSync`. A null statement means no verified amount. An explicit zero is a valid amount. A later scheduled refresh can replace a manual statement for the same period.

### Alerts and delivery

Register `WEBHOOKS` as an array of objects with `Workspace, Name, URL, Secret`. Use an HTTPS URL and at least 32 bytes of secret material. In `monitor.configure`, supply `Rules` with a unique `Name`, `Kind`, `Destination`, `Threshold` and `MaxAttempts` (1–20). Use `budget` for a positive percentage up to 100, `retirement` for days remaining or `incident` for consecutive failures. Days and failure counts must be positive integers.

An `incident` rule with a `Destination` raises one webhook event for each open incident of a provider and model. Later failed requests in the same incident raise no new event, even after the gateway removes the delivery record. A failure after a recovery starts a new incident.

`monitor.configure` replaces the complete configuration. Read it first with `monitor.get`, and include the existing `Rules` and `Publish` entries that you want to keep. The examples below contain only the new rules.

The gateway remembers budget, retirement, pool, credential and renewal conditions that already raised alerts when all fields of their rules stay the same, even if you reorder the rules or change other rules or publications. Changing or removing a rule clears its active alert conditions. A changed or re-added rule can raise a new alert when the condition is next evaluated. An unchanged rule can alert again after the condition clears and recurs.

To record alerts without a webhook, omit `Destination` and `MaxAttempts`. The gateway makes no outbound call for such a rule. Read its alerts with `monitor.get` in `Alerts`, each with the `Event` and the `Recorded` time. The gateway keeps an alert for 30 days and at most the 1,000 newest alerts per workspace.

```sh
printf '%s\n' '{"Rules":[{"Name":"budget","Kind":"budget","Threshold":80}]}' |
  delino-gateway rpc monitor.configure --input -
```

Three kinds watch [your accounts and pools](#plan-windows-and-usage):

- `pool`: `Threshold` is the percentage of accounts that cannot serve. With `Metric: depletion`, it is the number of hours before the projected depletion.
- `credential`: The rule raises an alert when an account has the status `reconnect_needed`, and when `ExpiresAt` is at most `Threshold` days away.
- `renewal`: The billing cycle ends in at most `Threshold` days. Each cycle raises one alert.

```sh
printf '%s\n' '{"Rules":[{"Name":"pool half down","Kind":"pool","Threshold":50},{"Name":"pool runs out","Kind":"pool","Metric":"depletion","Threshold":24},{"Name":"keys","Kind":"credential","Threshold":7},{"Name":"renewals","Kind":"renewal","Threshold":3}]}' |
  delino-gateway rpc monitor.configure --input -
```

For `anomaly`, set a multiplier greater than 1, `Dimension` (`workspace`, `key`, `provider` or `model`) and `Metric` (`requests`, `tokens`, `cost` or `error_rate`). The gateway compares the current UTC hour with the average of the same weekday and hour in the previous four weeks, using only the weeks that have data. Inspect `monitor.get` before replaying held deliveries with `monitor.replay` and `ID`. Verify `X-Delino-Gateway-Signature` against the raw body before parsing or using it. After it verifies, deduplicate by the `ID` field in the signed body. `X-Delino-Gateway-Event-ID` carries the same value for routing and logs, but the signature does not cover this header; do not use it as the deduplication key. A replay keeps the original ID.

The gateway keeps a held delivery for 30 days from the time it held the delivery. Then it discards the record, and you can no longer replay it. `monitor.get` shows in `Discarded` how many held deliveries of the workspace the gateway discarded. A replay ends the hold. If the delivery is held again, a new 30-day period starts.

Use `status.get` to check private status. Only add approved public labels in `Publish`. Each entry needs `Provider, Model, Label` and a `Fields` selection from `health`, `availability`, `incidents` and `updated`. Never include internal names or endpoint details in labels.

The public status page combines the entries of all workspaces and names no workspace, so each `Label` must be different in the whole installation. `monitor.configure` rejects a label that another workspace publishes. Before upgrading, give each published service a unique label.

### Hybrid installations

Register providers locally before enabling Hybrid. Set `HYBRID` to a JSON object with HTTPS `Endpoint`, `InstallationID`, `Validity` in nanoseconds (at least 1000000000), `MaxAttempts` (1–32) and optional HTTPS `WebhookURL`. Supply an installation-specific token and a separate base64 signing key of at least 32 bytes. Startup fails if the signing key is not valid base64. Line breaks in the value are ignored. Cloud selects routes within the local registry. Local configuration edits are restricted while Hybrid is active.

The installation initiates outbound Connect calls. Status includes version, last sync, expiry, serving state, sync failure and held count. Usage includes UTC hour, request count, input and output tokens and micro-USD across the installation. Delivery includes installation and event IDs. Mock traffic is excluded from billing. Keep inference, credentials and tool data local.

The installation waits at least five minutes after each UTC hour ends on its clock before sending that hour's usage. This gives Cloud time to close the same hour when its clock is behind. Status reports keep their one-minute schedule.

If sync fails, changes may be delayed until connectivity returns. The last valid policy permits calls only within its validity window. Expiry blocks new requests. The installation owner can check `hybrid.status`, restore connectivity and verify the active version before resuming. Investigate held items before `hybrid.replay` with the original `ID`. The receiver must deduplicate acknowledged events.

If you remove `WebhookURL` and restart the gateway, the first Hybrid flush discards pending and held webhook reports. `hybrid.status` and new Cloud status reports then exclude those entries. Pending and held Cloud usage and status events are retained. With a configured URL, held webhook reports remain available for replay.

Cloud stores a limited number of event IDs for each installation. At that capacity it rejects new events with `resource_exhausted`, and the installation holds them after `MaxAttempts`. Policy renewals continue. A held status report also stops newer reports to the same destination. After the Cloud operator raises the capacity, replay each held ID that `hybrid.status` names.

## Backup, upgrade and rollback

- Keep encrypted database backups and the installation key separately. Test an isolated recovery before upgrading. Use `backup.create` with a separate `Password` of 12–1024 bytes for a workspace archive. The caller must have both `manage_keys` and `view` in that workspace. Protect the base64 `Archive` and password independently. An archive can have up to 63 MiB of base64 text, so every returned archive fits the 64 MiB restore request. For a larger workspace, `backup.create` fails with `archive_too_large`. Use a database backup instead.
- If a backup job uses a service account without `view`, use `service.create` to create a replacement with `view` and `manage_keys`. The gateway sets a service account's permissions when you create it. Update `DELINO_GATEWAY_TOKEN` in the job and verify that it can create an archive. Before you revoke the old account, move other programs that use its token and replace any virtual keys that it owns.
- The caller needs both `manage` and `manage_keys` to restore a workspace. Preview `backup.restore` with `Archive, Password`. To restore into a new empty workspace, also supply `SourceWorkspace`. Review the overwrite scope and repeat with `Confirmation`. A workspace archive restores configuration and usage. Usage records keep their tag, customer and run values as sent, including URLs and labels named like secrets. The check that rejects inline secrets in archived configuration and grants does not apply to them. An in-place restore keeps live grants, counters and reservations. A transfer to a new workspace also carries settled spending, calendar windows and rate counters. Drain and reconcile work before capture. Transfers reject archives with outstanding reservations or unpriced usage. All restores require ledger data and usage records keyed by ID. Take a fresh archive if you used an older binary. Reprovision approved credentials separately. Routes with inactive credential versions stay disabled.
- To transfer selected grants, use a new team with only its default workspace and no client keys. Supply `GrantMappings` in both `backup.restore` calls. Each entry needs `SourceUser`, `SourceScope`, `Role` from an archived binding and `User` for an existing destination person without access to the team. Check the source IDs with `identity.list` before migration. The caller must have permission to assign each role. The preview lists the proposed team grants. Omitting mappings leaves all grants unchanged. Recheck revoked keys, active limits, idempotency and unsettled requests before admitting traffic.
- For full recovery, preserve the latest revocations, pending events, idempotency records and unresolved charges. An old database copy alone cannot establish that state. Keep the installation offline until you reconcile changes after the snapshot. Never replay work with an unknown upstream outcome.
- Drain traffic, record the current version and configuration, and verify schema compatibility in isolation. The preview uses schema version 1. Before upgrading, confirm that routing and account records have their current timestamps, cooldowns have reasons, and monitoring rules use declared values. The gateway refuses incomplete snapshots. Keep an untouched backup and use the previous binary to correct incompatible data before trying again. Do not mix versions or downgrade across incompatible schemas. Verify readiness, login, Mock inference and an authorized live smoke test before restoring traffic. Roll back configuration with a confirmed revision or restore a previous compatible binary and image. If storage changed incompatibly, recover from a validated backup and reconcile first.

## Compatibility

This preview introduces workspace routing, management, usage accounting and customer-side Hybrid integration. It does not guarantee compatibility with previous versions.
