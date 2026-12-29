# Settings reference

The server reads its settings from environment variables when it starts. Use the same values on every process of an installation, and restart the processes after a change. The command-line tool's variables are listed in the [command reference](/guide/gateway/cli).

Workspace settings, such as aliases and budgets, are not environment variables. See [Workspace configuration](/guide/gateway/configuration).

## Server

| Variable                                       | Default                       | Meaning                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                            |
| ---------------------------------------------- | ----------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `DATABASE_URL`                                 | Required                      | PostgreSQL connection URL. For a remote server, add `sslmode=verify-full`.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                         |
| `MASTER_KEY`                                   | Required                      | [Installation key](/guide/gateway/installation#master-key): 32 random bytes in Base64.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                             |
| `ADDR`                                         | `127.0.0.1:8080`              | Listen address. The container image sets `:8080`.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                  |
| `TRUSTED_PROXY`                                | `false`                       | Set to `true` only behind a [trusted proxy](/guide/gateway/deployment#tls). For password attempt limits, use the last IP in the last `X-Forwarded-For` header.                                                                                                                                                                                                                                                                                                                                                                                                                     |
| `PUBLIC_ORIGIN`                                | None                          | Optional origin that clients use to reach the gateway, such as `https://gateway.example.org`. The `polling_url`, `urls` and `unsigned_urls` links in managed [video](/guide/gateway/inference-api#operations) responses start with this origin. By default the variable is unset, so these links are root-relative paths such as `/api/v1/videos/<id>`. Use HTTPS, or HTTP only for `localhost` or a loopback address. The origin must have no user information, path, query or fragment. An invalid value prevents the server from starting. Requires a version later than 0.7.2. |
| `REQUEST_TTL`                                  | `720h`                        | Retention of request details and run traces.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                       |
| `USAGE_TTL`                                    | `8760h`                       | Retention of usage records, statements and budget alerts.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          |
| `AUDIT_TTL`                                    | `8760h`                       | Retention of the audit log.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                        |
| `IDEMPOTENCY_TTL`                              | `24h`                         | Retention of an [`Idempotency-Key`](/guide/gateway/inference-api#idempotency) after the request ends.                                                                                                                                                                                                                                                                                                                                                                                                                                                                              |
| `OIDC_ISSUER`, `OIDC_CLIENT_ID`                | Off                           | [Sign-in with OpenID Connect](/guide/gateway/access#oidc). Set both. The issuer must use HTTPS and be available when the server starts.                                                                                                                                                                                                                                                                                                                                                                                                                                            |
| `SECRET_STORES`                                | None                          | JSON array of [secret stores](#secret-stores).                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                     |
| `WEBHOOKS`                                     | None                          | JSON array of [webhook destinations](#webhooks).                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   |
| `STOP_ATTEMPTS`                                | `1`                           | Number of attempts to deliver an [agent run](/guide/gateway/agent-runs#stop)'s stop notification, from 1 to 20.                                                                                                                                                                                                                                                                                                                                                                                                                                                                    |
| `OPENAI_BILLING`                               | None                          | JSON array for the [import of OpenAI costs](/guide/gateway/usage#openai-billing).                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                  |
| `MODELS_DEV_URL`                               | `https://models.dev/api.json` | Source of the daily [model catalog](/guide/gateway/providers#models). Set the HTTPS URL of a mirror, or `off` to stop the download.                                                                                                                                                                                                                                                                                                                                                                                                                                                |
| `HYBRID`, `HYBRID_TOKEN`, `HYBRID_SIGNING_KEY` | Off                           | Connection to [Gateway Cloud](/guide/gateway/cloud#hybrid). Set all three.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                         |

Retention values are Go durations with the units `h`, `m` and `s`, such as `720h`. Days are not supported. The gateway keeps active and unsettled requests longer than these times.

`bootstrap` uses only `DATABASE_URL` and `MASTER_KEY`.

## Telemetry {#telemetry}

| Variable                             | Meaning                                                     |
| ------------------------------------ | ----------------------------------------------------------- |
| `OTEL_EXPORTER_OTLP_ENDPOINT`        | Base URL of an OTLP/HTTP collector.                         |
| `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` | Full URL for traces. It takes precedence over the base URL. |

The gateway exports only traces, and only if one of these variables is set. The URL cannot contain a user name, a query or a fragment. For metrics, scrape [`/metrics`](/guide/gateway/monitoring#metrics).

## Secret stores {#secret-stores}

`SECRET_STORES` registers secrets that the gateway can read or write. The management API accepts only the name of an entry, never an address or a path.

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

| Field       | Meaning                                                                                                                                                                                  |
| ----------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Workspace` | ID of the workspace that can use the entry.                                                                                                                                              |
| `Ref`       | Name of the entry. It is unique in the workspace.                                                                                                                                        |
| `Purpose`   | `provider`: the gateway reads a [provider key](/guide/gateway/providers#secret-reference). `delivery`: the gateway writes a [rotated virtual key](/guide/gateway/virtual-keys#schedule). |
| `Origin`    | Required for `provider`: the provider origin that can receive the key, such as `https://api.openai.com`. See [Approved origins](#secret-origin).                                         |
| `Backend`   | `vault`, `infisical`, `aws`, `google` or `azure`.                                                                                                                                        |
| `Secret`    | Name or path of the secret in the store.                                                                                                                                                 |
| `TokenEnv`  | Name of the environment variable that contains the store's token. It is optional only for `aws`, where it is the session token.                                                          |

| Backend     | Additional fields                                                                                           |
| ----------- | ----------------------------------------------------------------------------------------------------------- |
| `vault`     | `Endpoint` (HTTPS origin), `Mount` of a KV version 2 engine, and `Field`. A write replaces the entire path. |
| `infisical` | `Endpoint` (HTTPS origin), `Project`, `Environment`, and optionally `Path`, which starts with `/`.          |
| `aws`       | `Region`, and the variable names `AccessKeyEnv` and `SecretKeyEnv`.                                         |
| `google`    | `Project`.                                                                                                  |
| `azure`     | `Vault`, the name of the Key Vault.                                                                         |

- The gateway uses the token as is and does not renew it. If the token is short-lived, another process must supply a new one and restart the gateway.
- Use a read-only identity for `provider` and a separate write-only identity for `delivery`.
- One incorrect entry makes all entries unusable. The server still starts, but every use of a reference fails.

### Approved origins {#secret-origin}

A `provider` entry names the one provider origin that can receive its key. Set `Origin` to the scheme, host and any port of the provider's base URL, without a path. For the base URL `https://api.openai.com/v1`, the origin is `https://api.openai.com`. Write the port only if the base URL writes it. Plain HTTP is valid only for `localhost` or a loopback address.

You can use the reference only for a provider on that origin. The gateway checks the origin when you save the key and again before it reads the store. A `delivery` entry does not use `Origin`.

If you upgrade from a release without `Origin`, add it to each `provider` entry and restart the gateway. Until then, the gateway does not read the secret. You do not need to save the key again.

## Webhook destinations {#webhooks}

`WEBHOOKS` registers the destinations of [alerts](/guide/gateway/monitoring#alerts) and of stop notifications for [agent runs](/guide/gateway/agent-runs).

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

- `URL` must use HTTPS. The `Name` is unique in the workspace.
- `Secret` signs the events. It must be at least 32 bytes long. Create it with `openssl rand -hex 32`.
- This variable contains secrets, so supply it from a secret manager.

An incorrect value does not stop the server. The error appears when you save an alert rule that uses the destination.

## Incorrect settings

If a setting is incorrect, `serve` ends with `gateway failed. Check the installation settings, database and listener`. The message does not say which setting is wrong. [Troubleshooting](/guide/gateway/troubleshooting#start) shows how to find it.
