# Security and data

This page describes what the gateway stores, which data leaves it, and how to replace each credential.

## Data that the gateway stores

The state is in the PostgreSQL table `delino_gateway_state`. The table `delino_gateway_documents` contains a copy of the public catalog of models.dev. The gateway encrypts the content with AES-256-GCM and the installation key before it writes to the database. A database administrator without `MASTER_KEY` cannot read it.

| Data                                                                  | Stored as                                  | Retention                           |
| --------------------------------------------------------------------- | ------------------------------------------ | ----------------------------------- |
| Configuration, organizations, email addresses and roles               | Encrypted with the state                   | Until you change it                 |
| Passwords                                                             | PBKDF2-SHA256 hash with 600,000 iterations | Until a reset                       |
| Provider keys                                                         | Encrypted a second time, for one workspace | Until you revoke them               |
| Own accounts: plan, use, and your statement that the account is yours | Encrypted with the state                   | Until you remove the account        |
| Virtual keys, sessions, service tokens and one-time tokens            | SHA-256 digest only                        | Keys: permanent. Sessions: 12 hours |
| Request details: route, status, times, tokens and cost                | Encrypted with the state                   | 30 days                             |
| Usage records with labels and customer IDs                            | Encrypted with the state                   | 365 days                            |
| Audit log                                                             | Encrypted with the state                   | 365 days                            |
| IDs of files, batches, videos and stored responses                    | Encrypted with the state                   | Until they expire or are deleted    |

[Settings](/guide/gateway/settings) change the retention times.

## Data that the gateway does not store

- The gateway does not store prompts, responses, files or tool arguments. The only exception is the [result cache](/guide/gateway/configuration#cache), which is off by default and stores encrypted responses.
- Logs, metrics and traces contain request IDs, codes and durations. They do not contain contents, tokens or the error texts of providers.
- The gateway reports no telemetry to Delino.

The labels, customer IDs and session IDs come from your applications. Do not put personal data or secrets in them. A session ID is stored only as a digest.

## Data that leaves the gateway

| Destination                                 | Data                                                                                                                                              |
| ------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------- |
| Model provider                              | The request body, a few [protocol headers](/guide/gateway/inference-api#request-headers) and the provider key.                                    |
| Second model provider                       | A copy of some requests, only if [shadow traffic](/guide/gateway/configuration#shadow) is on.                                                     |
| Secret stores                               | Requests for the registered secrets, and rotated virtual keys.                                                                                    |
| models.dev                                  | Once a day, a request for the public model catalog without data about your installation. [`MODELS_DEV_URL`](/guide/gateway/settings) can stop it. |
| Usage API of OpenCode Go and MiniMax M Plan | Requests with your provider key for the use of the plan, only for your [own accounts](/guide/gateway/account-pools#windows).                      |
| Webhooks                                    | Event data: workspace ID, scope, rule and numbers.                                                                                                |
| OTLP collector                              | One span with the request ID for each request.                                                                                                    |
| Gateway Cloud, Hybrid                       | The published policy, the status and hourly totals. See [the list](/guide/gateway/cloud#hybrid-data).                                             |

The provider processes the inputs with its own terms and retention. Check them before you send customer data. An access rule for [regions and retention](/guide/gateway/policies#access) compares only the values that you entered.

In [hosted inference](/guide/gateway/cloud#hosted), requests go through servers of Delino. The same storage rules apply there, and Delino keeps the installation key.

## Protection of the gateway

- Virtual keys and management tokens are separate. An application with a virtual key cannot read or change the configuration.
- An unknown price, an unknown feature, a stale model or a missing permission causes a refusal, not a call.
- The gateway sends a provider key only to the registered base URL, and does not follow redirects.
- An [own account](/guide/gateway/account-pools#rules) answers only for the virtual keys of its owner. An admin cannot use it.
- An AI agent that uses the [MCP server](/guide/gateway/ai-agents) never gets a provider key.
- The console keeps the session in a cookie that scripts cannot read (`HttpOnly`, `SameSite=Strict`, and `Secure` over HTTPS). It uses no external servers.
- A blocked or permitted tool call is only a decision about the model request. The program that runs the tool must check the permission again.

Your tasks are TLS, the restriction of `/metrics`, the database access and the secret manager. See [Deployment](/guide/gateway/deployment).

## Replace a credential {#rotate}

| Credential                         | Prefix          | How to replace it                                                                                                |
| ---------------------------------- | --------------- | ---------------------------------------------------------------------------------------------------------------- |
| Virtual key                        | `dgv_`          | [Rotate the key](/guide/gateway/virtual-keys#rotate), with an overlap if necessary.                              |
| Ephemeral key                      | `dge_`          | Revoke it, and issue a new one.                                                                                  |
| Provider key                       | Of the provider | [Save a new secret](/guide/gateway/providers#rotate) with the same name.                                         |
| Provider key of an own account     | Of the provider | `delino-gateway account reconnect`. See [Pools of your own accounts](/guide/gateway/account-pools#manage).       |
| Service account token              | `dgsa_`         | Create a new service account, and revoke the old one.                                                            |
| Personal session                   | `dgs_`          | Revoke it in **My sessions**, and sign in again.                                                                 |
| Password                           | None            | The installation owner [creates a recovery token](/guide/gateway/access).                                        |
| Hybrid token and signing key       | `dgh_`          | `delino-gateway cloud rotate`. See [Gateway Cloud](/guide/gateway/cloud#hybrid).                                 |
| Webhook secret, secret store token | None            | Change the setting on every process, and restart the gateway.                                                    |
| Database password                  | None            | Change it in PostgreSQL and in `DATABASE_URL`, and restart the gateway.                                          |
| Installation key `MASTER_KEY`      | None            | It cannot be replaced. Create a new installation, and [move the workspaces](/guide/gateway/backup-upgrade#move). |

## If a credential is exposed

1. Revoke it immediately. For a provider key, revoke it at the provider first.
2. Open **Health**, and then **Audit log**, and look for operations that you do not know. For a virtual key, look at its requests and its cost.
3. If an agent run used it, [stop the run](/guide/gateway/agent-runs#stop) and its process.
4. Issue a new credential with only the necessary permissions and limits.

If `MASTER_KEY` and a copy of the database are exposed together, somebody can read all provider keys and the complete state. Revoke all provider keys, and create a new installation.

## Report a security problem

Do not open a public issue. [Send a private report on GitHub](https://github.com/delinoio/mono/security/advisories/new).

## Next steps

- [Users and access](/guide/gateway/access) describes roles and service accounts.
- [Deployment](/guide/gateway/deployment) has a checklist for production.
