# Troubleshooting

Find the message, the status or the code that you see. Each entry gives the cause and the fix.

Two tools answer most questions about a refused request:

- The `X-Delino-Gateway-Code` header of the response names the error. The [inference API](/guide/gateway/inference-api#errors) lists all codes.
- A [simulation](/guide/gateway/routing#simulate) shows why each route was refused.

## The gateway does not start {#start}

`serve` prints one message for all problems: `gateway failed. Check the installation settings, database and listener`. Check these causes in this order:

1. **Database:** Connect with `psql "$DATABASE_URL"` from the same host or container. The role must be able to create a table. In a container, `127.0.0.1` is not the host.
2. **Installation key:** This command must print `32`:

   ```sh
   printf '%s' "$MASTER_KEY" | openssl base64 -d -A | wc -c
   ```

   The key must also be the key that created the database content. Another key gives the same message.

3. **Listen address:** Another process possibly uses the port of `ADDR`.
4. **Retention values:** `REQUEST_TTL`, `USAGE_TTL`, `AUDIT_TTL` and `IDEMPOTENCY_TTL` must be positive, with the units `h`, `m` or `s`. `30d` is not valid.
5. **Optional settings:** Remove `OIDC_ISSUER`, `OIDC_CLIENT_ID`, `HYBRID`, `OPENAI_BILLING`, `STOP_ATTEMPTS` and the OTLP endpoints, and add them again one at a time. The OIDC issuer must answer when the gateway starts.

| Message                                                                                                  | Cause and fix                                                                                                                   |
| -------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------- |
| `incompatible installation state. Use a new database for Delino Gateway`                                 | The database belongs to a different, older product. Use an empty database.                                                      |
| `bootstrap failed. Check installation settings and password requirements. If an owner exists, use login` | The settings are incorrect, the password has fewer than 12 bytes, the email address is not valid, or an owner exists.           |
| `This Gateway build includes the API and CLI only.`                                                      | The executable was built without the console. Use a release, or [build it with the console](/guide/gateway/installation#build). |

`GET /readyz` returns 503 if the gateway cannot read its database. With [Hybrid](/guide/gateway/cloud#hybrid), it also returns 503 without a valid policy.

## Errors of the CLI

| Message                                                                       | Cause and fix                                                                                                                                                                                                                                                                                                                                                         |
| ----------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `gateway connection failed. Check the URL and action outcome before retrying` | The address is incorrect, the server does not run, or the call took more than two minutes. Before you repeat a change, check whether it was saved.                                                                                                                                                                                                                    |
| `use HTTPS or a local HTTP URL with a loopback IP address`                    | Use `http://127.0.0.1:8080` and not `http://localhost:8080`. For another host, use HTTPS.                                                                                                                                                                                                                                                                             |
| `pipe a password or set DELINO_GATEWAY_PASSWORD to avoid terminal echo`       | The command does not ask for a password. [Pipe it](/guide/gateway/cli#session).                                                                                                                                                                                                                                                                                       |
| `sign in again or check the service account token`                            | The session expired after 12 hours, `DELINO_GATEWAY_TOKEN` is empty, or the token was revoked.                                                                                                                                                                                                                                                                        |
| `access denied. Check the workspace and role grants`                          | Your [role](/guide/gateway/access#roles) does not permit the action, or `DELINO_GATEWAY_WORKSPACE` is missing or incorrect. While Hybrid is active, local changes of the policy are also refused.                                                                                                                                                                     |
| `check the action name and input fields`                                      | The action does not exist, a field name or a value is incorrect, or the JSON refers to an object that does not exist. Field names start with a capital letter. `message`, `field` and `hint` in the same line describe the problem. `field` is the path in the input, for example `/Routes/0/Provider`. `delino-gateway actions <action>` shows the permitted fields. |
| `refresh the current state before submitting changes`                         | The object exists, or the configuration changed after the preview. Read it, and try again.                                                                                                                                                                                                                                                                            |
| `input must be one JSON object`                                               | The input is empty, is not JSON, or is a list.                                                                                                                                                                                                                                                                                                                        |

In a version after 0.3.0, an `invalid_argument` error names the field and the problem, if you can correct the input. These are frequent causes:

- `provider.set`: The base URL uses HTTP for a host that is not local, or contains a query. Or the provider has a key, and you changed the base URL.
- `provider.delete`: A route or a provider key still uses the provider.
- `alias.set`: The provider does not exist, the provider requires a key and the route has none, the provider key belongs to another provider, or the alias mixes mock and real routes. Two routes with the same provider, key, model and version are also refused.
- `policy.set`: A window has no `TimeZone`, or `Reset` is not in the format `HH:MM`. Or `Priorities` contains a class that the queue does not define.
- `monitor.configure`: The destination is not in `WEBHOOKS` for this workspace.
- `config.preview`: The document contains a field with the name of a secret, such as `api_key`, or an unknown field.

## An application gets an error

### 400 `invalid_request`

The gateway knows the fields of each API, and refuses others. Remove fields and query parameters that are not part of the native API. A frequent cause is a request without a `model` in a workspace without a default alias. In version 0.3.0 and earlier, the `client.beta` methods of the [Anthropic SDK](/guide/gateway/applications) are another cause.

### 401 `authentication`

- The virtual key is incorrect, expired or revoked. Issued tokens start with `dgv_` or `dge_`.
- The application sends two different credentials, for example in `Authorization` and `X-Api-Key`.
- An ephemeral key of a run needs the `X-Delino-Gateway-Run` header. A stopped run accepts no requests.
- A management token (`dgs_` or `dgsa_`) does not work for inference.

### 401 or 403 `upstream_failure`

The provider refused the provider key or the request, and no other route could serve it. Check the key at the provider, and [save the new secret](/guide/gateway/providers#rotate). `credential.list` shows if the key is [blocked](/guide/gateway/routing#blocked-keys).

### `credential_exhausted`

The account at the provider has no balance, quota or subscription. This is not a budget of the gateway. Correct the account at the provider, and save the provider key again with the same name. Then the gateway uses it immediately.

### 402 `budget_exhausted`

A budget or a lifetime cap ended. Use `policy.get` with the key, and look at **Budget alerts** in **Health**. Uncertain requests keep a part of the budget: [settle them](/guide/gateway/usage#settle). Increase the limit, or wait for the next period.

### 403 `permission_denied`

- The owner of the virtual key no longer has the `use` permission in the workspace.
- A content or tool rule blocked the request. The `Events` of the request show the rule.
- The key policy has no `TrustedCustomer` for the customer header, or does not permit the priority class.
- With Hybrid, the policy expired.

### 422 `no_eligible_route` {#denied}

The alias does not exist, or no route can serve the request. Simulate the request, and look for the reasons in `Denied`:

| Reason                                                  | Fix                                                                                                                                                                 |
| ------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| No entry in `Denied`                                    | The alias name is incorrect, or the request has no model and there is no default alias.                                                                             |
| `unsupported:/v1/...`                                   | Add the path to the `Operations` of the provider.                                                                                                                   |
| `unsupported:streaming`, `unsupported:tools` and others | Add the feature to the `Features` of the route, if the model supports it.                                                                                           |
| `context_limit`                                         | Set the `Context` of the route. If it is set, the input and the maximum output are too large.                                                                       |
| `model_denied`, `provider_denied`                       | The policy or the virtual key does not permit the route. `Models` must contain the model ID of the provider, not the alias.                                         |
| `region_denied`, `retention_denied`, `local_only`       | The access rules do not fit the `Region`, the `RetentionDays` or the provider.                                                                                      |
| `ip_denied`                                             | The client address is not in `CIDRs`. Behind a proxy, this is the address of the proxy.                                                                             |
| `credential_grant_denied`                               | The provider key is restricted to other users, virtual keys or models.                                                                                              |
| `credential_unavailable`                                | The provider key is missing, or its secret store did not answer in the last 30 seconds.                                                                             |
| `pool_owner_denied`, `account_owner_denied`             | The virtual key belongs to another person than the [pool or the account](/guide/gateway/account-pools#rules).                                                       |
| `key_holder_denied`                                     | Another person issued, rotated or derived the virtual key, or an older version issued it. [Rotate the key](/guide/gateway/virtual-keys#rotate) yourself.            |
| `account_owner_unavailable`                             | The owner has no `use` permission in the workspace, or had a password recovery. After a recovery, [confirm the account](/guide/gateway/account-pools#manage) again. |
| `model_not_offered`                                     | The provider of the account does not list the model. Look at `model.list`, or add the name to the `Models` of the [pool](/guide/gateway/account-pools#pool).        |
| `pool_without_accounts`                                 | The pool is empty. [Connect an account](/guide/gateway/account-pools#connect).                                                                                      |
| `key_unavailable`                                       | The provider key is [blocked](/guide/gateway/routing#blocked-keys). `Block` in `credential.list` shows the cause and the end.                                       |
| `quota_exhausted`                                       | The provider reported that its quota is used up. Wait for the reset time in **Provider keys**.                                                                      |
| `provider_unhealthy`                                    | The model failed several times in sequence. It needs a successful [health probe](/guide/gateway/routing#health).                                                    |
| `stale_model`                                           | The last sync of the model list failed, or the model is no longer in it. [Sync](/guide/gateway/providers#models) again.                                             |
| `retired_model`                                         | The retirement date is over. Bind another model.                                                                                                                    |

If the simulation finds a route, but `Denial` has a text such as `budget exhausted` or `rate limit reached`, a limit refuses the request.

### 429

`rate_limit` comes from the `RPM` or `TPM` limit of the gateway, or from the provider. The request log shows an attempt with status 429 if it comes from the provider. For `capacity`, increase `Concurrency` or turn on the [queue](/guide/gateway/policies#queue). For `queue_full` and `queue_expired`, increase the concurrency or the queue limits.

### 502 `uncertain` and 504 `timeout`

The provider possibly did the work. Look at its usage before you send the request again, and [settle the request](/guide/gateway/usage#settle).

If long responses always end after 120 seconds, increase `TimeoutSeconds` in the [workspace](/guide/gateway/configuration#settings) and also in each route of the alias.

### 503 `price_unknown`

The route has no input or output price, or the request contains a file whose cost cannot be estimated. Set the prices in the route or in the model catalog. For a free model, see [Prices of zero](/guide/gateway/providers#zero-prices).

### 503 `verification_failed`

The gateway cannot use its database, or it is shutting down. Check `GET /readyz`.

## The console

| Problem                                            | Cause and fix                                                                                                                                                                                                   |
| -------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| The sign-in page opens again after a reload        | The session expired, or the browser blocks cookies or tab storage. Each browser tab has its own session. After an invitation, a password reset or an OIDC sign-in, a reload always ends the session in the tab. |
| `No workspace selected.`                           | You have no role that includes a workspace. Ask an admin for a role.                                                                                                                                            |
| `Stale data. Refresh to check for changes.`        | The page is older than one minute. Select **Refresh**.                                                                                                                                                          |
| A button that another person has is missing        | Your role does not have the permission.                                                                                                                                                                         |
| **Usage** is empty after a test                    | Mock requests are not recorded in the usage. Look in **Requests**.                                                                                                                                              |
| `That provider already exists. Choose a new name.` | The console does not replace a provider. Use [`provider.set`](/guide/gateway/providers) in the CLI.                                                                                                             |

## Alerts do not arrive

1. Open **Health**, and then **Alert rules & Webhooks**. A held delivery used all its attempts. Correct the receiver, and retry the event.
2. If there is no delivery, the condition did not occur, or the rule started after it occurred. A budget rule sends one event for each budget period.
3. Make sure that `WEBHOOKS` is the same on every process.
4. The receiver must answer with a status from 200 to 299 within 10 seconds.

## Own accounts and AI agents {#accounts}

| Problem                                              | Cause and fix                                                                                                                                                                           |
| ---------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Result: unverified` after `account connect`         | The key is saved, but nothing shows yet that the provider accepts it. Look at `delino-gateway account status` later, or add `--test` to send one real request, which can cost money.    |
| `Result: rejected`, or the status `reconnect_needed` | The provider refused the key, or the key expired. Create a new key, and use `delino-gateway account reconnect <name>`.                                                                  |
| The command asks for a statement, and saves nothing  | Read the terms of the provider. If the statement is true for your account, add `--own-account`.                                                                                         |
| The local page does not open                         | The page is available only on the computer where the command runs, for 10 minutes. On a remote computer, use a terminal or `--stdin`.                                                   |
| An own account shows no value or no used part        | The model has no price, or the plan has no fee and no `LimitUSD`. [Describe the plan](/guide/gateway/account-pools#plan).                                                               |
| The agent does not see the tools of the gateway      | Restart the client after `mcp install`. Check the login with `delino-gateway whoami`. The server uses the saved login, and gets an environment variable only if the client forwards it. |
| `this action needs a server with --allow <level>`    | The [level](/guide/gateway/ai-agents#levels) of the MCP server is too low. If you agree with the change, run `mcp install` again with this level.                                       |

## Get help

[Open a GitHub issue](https://github.com/delinoio/mono/issues/new). Include the version, the request IDs, the expected result, the actual result and a small example with invented data. Do not include tokens, prompts, provider keys or a complete configuration.
