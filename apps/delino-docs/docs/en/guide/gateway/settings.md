# Settings reference

The server reads its settings from environment variables when it starts. Use the same values on every process of an installation, and restart the processes after a change. The variables of the command-line tool are in the [command reference](/guide/gateway/cli).

The settings of a workspace, such as aliases and budgets, are not environment variables. See [Workspace configuration](/guide/gateway/configuration).

## Server

| Variable                                       | Default                       | Meaning                                                                                                                             |
| ---------------------------------------------- | ----------------------------- | ----------------------------------------------------------------------------------------------------------------------------------- |
| `DATABASE_URL`                                 | Required                      | PostgreSQL connection URL. For a remote server, add `sslmode=verify-full`.                                                          |
| `MASTER_KEY`                                   | Required                      | [Installation key](/guide/gateway/installation#master-key): 32 random bytes in Base64.                                              |
| `ADDR`                                         | `127.0.0.1:8080`              | Listen address. The container image sets `:8080`.                                                                                   |
| `REQUEST_TTL`                                  | `720h`                        | Retention of request details and run traces.                                                                                        |
| `USAGE_TTL`                                    | `8760h`                       | Retention of usage records, statements and budget alerts.                                                                           |
| `AUDIT_TTL`                                    | `8760h`                       | Retention of the audit log.                                                                                                         |
| `IDEMPOTENCY_TTL`                              | `24h`                         | Retention of an [`Idempotency-Key`](/guide/gateway/inference-api#idempotency) after the request ends.                               |
| `OIDC_ISSUER`, `OIDC_CLIENT_ID`                | Off                           | [Sign-in with OpenID Connect](/guide/gateway/access#oidc). Set both. The issuer must use HTTPS and be available at the start.       |
| `SECRET_STORES`                                | None                          | JSON array of [secret stores](#secret-stores).                                                                                      |
| `WEBHOOKS`                                     | None                          | JSON array of [webhook destinations](#webhooks).                                                                                    |
| `STOP_ATTEMPTS`                                | `1`                           | Attempts to deliver the stop notification of an [agent run](/guide/gateway/agent-runs#stop), from 1 to 20.                          |
| `OPENAI_BILLING`                               | None                          | JSON array for the [import of OpenAI costs](/guide/gateway/usage#openai-billing).                                                   |
| `MODELS_DEV_URL`                               | `https://models.dev/api.json` | Source of the daily [model catalog](/guide/gateway/providers#models). Set the HTTPS URL of a mirror, or `off` to stop the download. |
| `HYBRID`, `HYBRID_TOKEN`, `HYBRID_SIGNING_KEY` | Off                           | Connection to [Gateway Cloud](/guide/gateway/cloud#hybrid). Set all three.                                                          |

Retention values are Go durations with the units `h`, `m` and `s`, such as `720h`. Days are not a unit. The gateway keeps active and unsettled requests longer than these times.

`bootstrap` uses only `DATABASE_URL` and `MASTER_KEY`.

## Telemetry {#telemetry}

| Variable                             | Meaning                                                     |
| ------------------------------------ | ----------------------------------------------------------- |
| `OTEL_EXPORTER_OTLP_ENDPOINT`        | Base URL of an OTLP/HTTP collector.                         |
| `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` | Complete URL for traces. It has priority over the base URL. |

The gateway exports only traces, and only if one of these variables is set. The URL cannot contain a user name, a query or a fragment. For metrics, scrape [`/metrics`](/guide/gateway/monitoring#metrics).

## Secret stores {#secret-stores}

`SECRET_STORES` registers secrets that the gateway can read or write. The management API accepts only the name of an entry, never an address or a path.

```json
[
  {
    "Workspace": "<workspace-id>",
    "Ref": "team-inference",
    "Purpose": "provider",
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
| `Backend`   | `vault`, `infisical`, `aws`, `google` or `azure`.                                                                                                                                        |
| `Secret`    | Name or path of the secret in the store.                                                                                                                                                 |
| `TokenEnv`  | Name of the environment variable that has the token for the store. It is optional only for `aws`, where it is the session token.                                                         |

| Backend     | Additional fields                                                                                             |
| ----------- | ------------------------------------------------------------------------------------------------------------- |
| `vault`     | `Endpoint` (HTTPS origin), `Mount` of a KV version 2 engine, and `Field`. A write replaces the complete path. |
| `infisical` | `Endpoint` (HTTPS origin), `Project`, `Environment`, and optionally `Path`, which starts with `/`.            |
| `aws`       | `Region`, and the variable names `AccessKeyEnv` and `SecretKeyEnv`.                                           |
| `google`    | `Project`.                                                                                                    |
| `azure`     | `Vault`, the name of the Key Vault.                                                                           |

- The gateway uses the token as it is, and does not renew it. If the token has a short life, another process must supply a new one and restart the gateway.
- Use one identity that can only read for `provider`, and another identity that can only write for `delivery`.
- One incorrect entry makes all entries unusable. The server still starts, and each use of a reference fails.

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
- `Secret` signs the events. It has at least 32 bytes. Create it with `openssl rand -hex 32`.
- This variable contains secrets, so supply it from a secret manager.

An incorrect value does not stop the server. The error appears when you save an alert rule that uses the destination.

## Incorrect settings

If a setting is incorrect, `serve` ends with `gateway failed. Check the installation settings, database and listener`. The message does not name the setting. [Troubleshooting](/guide/gateway/troubleshooting#start) shows how to find it.
