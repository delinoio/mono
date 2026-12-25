# Deployment

This page describes a server for a team: TLS, the network, the service manager, replicas and the monitoring of the process. First, do the steps in [Installation](/guide/gateway/installation).

## Requirements

- A PostgreSQL database that only the gateway uses. For a database on another host, use TLS with certificate verification: add `sslmode=verify-full` to `DATABASE_URL`.
- A reverse proxy or a load balancer that terminates TLS. The gateway itself serves only HTTP.
- A secret manager for `MASTER_KEY`, the database password and the tokens of integrations.

## Put TLS in front of the gateway {#tls}

The gateway listens on `127.0.0.1:8080` by default, so a proxy on the same host can reach it. For a proxy on another host, set `ADDR`, for example `:8080`, and permit only the proxy in your firewall.

Publish only these paths:

| Path                                    | Users                                                                       |
| --------------------------------------- | --------------------------------------------------------------------------- |
| `/v1/`, `/v1beta/`, `/api/v1/`          | Applications                                                                |
| `/`, `/console/`                        | People who use the console                                                  |
| `/delino.gateway.v1.ManagementService/` | The console, the CLI and service accounts                                   |
| `/status`                               | Anybody, if you [publish a status](/guide/gateway/monitoring#public-status) |
| `/llms.txt`                             | AI agents. A fixed public text without data about your installation         |

Keep `/metrics`, `/livez` and `/readyz` private. They need no authentication.

This example is for Caddy. It gets a certificate, and does not publish the private paths:

```text
gateway.example.org {
  @private path /metrics /livez /readyz
  respond @private 404
  reverse_proxy 127.0.0.1:8080
}
```

Configure the proxy with these rules:

- Do not buffer responses. Streams must reach the client immediately. Permit WebSocket connections if you use Realtime.
- Set the time limits of the proxy higher than the [time limit of the gateway](/guide/gateway/inference-api#limits).
- Permit request bodies of up to 64 MiB, if your applications send files or images.
- Do not write bodies, query strings or the headers `Authorization`, `X-Api-Key` and `X-Goog-Api-Key` to the log.
- If you need to restrict client networks, do it in the proxy. The gateway sees only the [address of the proxy](/guide/gateway/policies#access).

The management API and the inference API can have different host names or networks. For example, publish the inference paths to your applications, and the other paths only in your office network.

The gateway needs outbound HTTPS to the providers, and to the secret stores, webhooks and identity provider that you configure. It also reads the public [model catalog](/guide/gateway/providers#models) from `https://models.dev`, unless you set `MODELS_DEV_URL`.

## Run it as a service

This example is a systemd unit. Create a system user `delino-gateway`, and write the settings to `/etc/delino-gateway/env` with the mode `0600`, as `NAME=value` lines. Put a JSON value in single quotes.

```ini
[Unit]
Description=Delino Gateway
After=network-online.target
Wants=network-online.target

[Service]
User=delino-gateway
EnvironmentFile=/etc/delino-gateway/env
ExecStart=/usr/local/bin/delino-gateway serve
Restart=on-failure
TimeoutStopSec=45

[Install]
WantedBy=multi-user.target
```

With containers, supply the settings from the secret function of your platform. The container needs no volume.

## Stop the gateway {#stop}

After SIGTERM or SIGINT, the gateway refuses new connections and gives active requests 15 seconds to end. A request that did not reach a provider yet gets status 503.

After 15 seconds, the gateway cancels the remaining requests, records them as `uncertain` and exits with status 1. [Settle these requests](/guide/gateway/usage#settle). If all requests ended in time, the exit status is 0.

Give the process at least 35 seconds before your service manager kills it:

- systemd: `TimeoutStopSec=45`.
- Docker: `docker stop -t 35 <container>`. The default of 10 seconds is too short.
- Kubernetes: `terminationGracePeriodSeconds: 45`.

## Run more than one process {#replicas}

You can run several gateway processes with the same database. All processes share budgets, rate limits, sessions and the queue.

- Use the same version, `DATABASE_URL`, `MASTER_KEY` and settings on each process. Secret stores and webhooks are settings of each process, so a difference causes errors on only some requests.
- The load balancer needs no session affinity.
- Scrape `/metrics` on each process.

More processes improve the availability. They do not increase the number of write operations for each second, because all processes write to the same database row. Each inference request causes several write operations, and the time of each one increases with the retained requests, usage records and audit entries. If the gateway becomes slow, decrease [`REQUEST_TTL`, `USAGE_TTL` and `AUDIT_TTL`](/guide/gateway/settings), and test with realistic load.

## Check the health of the process {#health}

| Endpoint      | Success | Use                                                                                                                              |
| ------------- | ------- | -------------------------------------------------------------------------------------------------------------------------------- |
| `GET /livez`  | 204     | The process runs. Use it to decide on a restart.                                                                                 |
| `GET /readyz` | 204     | The gateway can read its database and, with Hybrid, has a valid policy. Use it for the load balancer. The failure status is 503. |

The state of the providers does not change these results. [Requests and monitoring](/guide/gateway/monitoring) describes metrics, traces and alerts.

## Checklist for production

1. `MASTER_KEY` is in a secret manager, and separate from the database backups.
2. The database has daily backups, and you tested a [restore](/guide/gateway/backup-upgrade#disaster).
3. TLS is active, and `/metrics` is not public.
4. The workspace has a [budget](/guide/gateway/policies#budgets), and each virtual key has limits.
5. [Health probes](/guide/gateway/routing#health) are on, or you set `Failures` for providers without a model list.
6. [Alerts](/guide/gateway/monitoring#alerts) for budgets and incidents reach your team.
7. Applications send no automatic [retries](/guide/gateway/applications#retries) for uncertain requests.

## Remove the gateway {#removal}

1. Change your applications to another endpoint, and revoke the virtual keys.
2. Revoke the provider keys at each provider.
3. Stop the gateway, and remove the executable or the container image.
4. Delete the database and its backups, if you no longer need the usage and audit records. Then delete the installation key.

## Next steps

- [Backup and upgrade](/guide/gateway/backup-upgrade)
- [Settings reference](/guide/gateway/settings)
