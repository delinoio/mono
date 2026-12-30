# Deployment

This page describes how to set up a server for a team: TLS, the network, the service manager, replicas and process monitoring. Complete the steps in [Installation](/guide/gateway/installation) first.

## Requirements

- A PostgreSQL database that only the gateway uses. For a database on another host, use TLS with certificate verification: add `sslmode=verify-full` to `DATABASE_URL`.
- A reverse proxy or a load balancer that terminates TLS. The gateway itself serves only HTTP.
- A secret manager for `MASTER_KEY`, the database password and integration tokens.

## Put TLS in front of the gateway {#tls}

The gateway listens on `127.0.0.1:8080` by default, so a proxy on the same host can reach it. For a proxy on another host, set `ADDR`, for example `:8080`, and allow only the proxy in your firewall.

Publish only these paths:

| Path                                    | Users                                                                      |
| --------------------------------------- | -------------------------------------------------------------------------- |
| `/v1/`, `/v1beta/`, `/api/v1/`          | Applications                                                               |
| `/`, `/console/`                        | People who use the console                                                 |
| `/delino.gateway.v1.ManagementService/` | The console, the CLI and service accounts                                  |
| `/status`                               | Anyone, if you [publish a status](/guide/gateway/monitoring#public-status) |
| `/llms.txt`                             | AI agents. A fixed public text without data about your installation        |

Keep `/metrics`, `/livez` and `/readyz` private. They do not require authentication.

This example is for Caddy. It obtains a certificate and does not publish the private paths:

```text
gateway.example.org {
  @private path /metrics /livez /readyz
  respond @private 404
  reverse_proxy 127.0.0.1:8080
}
```

Configure the proxy with these rules:

- Do not buffer responses. Streams must reach the client immediately. Allow WebSocket connections if you use Realtime.
- Set the proxy's time limits higher than the [gateway's time limit](/guide/gateway/inference-api#limits).
- Allow request bodies of up to 64 MiB if your applications send files or images.
- Do not write bodies, query strings or the headers `Authorization`, `X-Api-Key` and `X-Goog-Api-Key` to the log.
- If you need to restrict client networks, do it in the proxy. Inference IP rules use the [proxy's address](/guide/gateway/policies#access).

In versions later than 0.7.4, for password sign-in, invitation acceptance and password recovery, the gateway tracks attempts by client IP as well as by email or ticket. By default, the gateway skips IP counting for connections from loopback peers. If your proxy reaches the gateway over a non-loopback connection, such as from the host of a Docker Compose installation, set `TRUSTED_PROXY=true`. Otherwise, all users of the proxy share its IP count. Only the trusted proxy should be able to reach the gateway listener. Configure it to set the final `X-Forwarded-For` entry to the verified client IP.

The management API and the inference API can have different host names or networks. For example, publish the inference paths to your applications, and the other paths only on your office network.

The gateway needs outbound HTTPS to the providers, and to the secret stores, webhooks and identity provider that you configure. It also reads the public [model catalog](/guide/gateway/providers#models) from `https://models.dev`, unless you set `MODELS_DEV_URL`.

## Run it as a service

This example is a systemd unit. Create a system user `delino-gateway`, and write the settings to `/etc/delino-gateway/env` with mode `0600`, as `NAME=value` lines. Put a JSON value in single quotes.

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

With containers, supply the settings from your platform's secret feature. The container does not need a volume.

## Stop the gateway {#stop}

After SIGTERM or SIGINT, the gateway refuses new connections and gives active requests 15 seconds to finish. A request that has not reached a provider yet gets status 503.

After 15 seconds, the gateway cancels the remaining requests, records them as `uncertain` and exits with status 1. [Settle these requests](/guide/gateway/usage#settle). If all requests finished in time, the exit status is 0.

Give the process at least 35 seconds before your service manager kills it:

- systemd: `TimeoutStopSec=45`.
- Docker: `docker stop -t 35 <container>`. The default of 10 seconds is too short.
- Kubernetes: `terminationGracePeriodSeconds: 45`.

## Run more than one process {#replicas}

You can run several gateway processes with the same database. All processes share budgets, inference rate limits, sessions and the queue. In versions later than 0.7.4, password attempt limits are local to each process and reset on restart. Each process allows up to ten attempts in total per email or ticket and per client IP, counting failures in the last 15 minutes and attempts still in progress. When the gateway refuses an attempt, it returns HTTP 429 with `Retry-After`.

- Use the same version, `DATABASE_URL`, `MASTER_KEY` and settings on each process. Secret stores and webhooks are configured per process, so a difference causes errors on only some requests.
- The load balancer does not need session affinity.
- Scrape `/metrics` on each process.

More processes improve availability. They do not increase the number of write operations per second, because all processes write to the same database row. Each inference request causes several write operations, and each one takes longer as the number of retained requests, usage records and audit entries grows. If the gateway becomes slow, decrease [`REQUEST_TTL`, `USAGE_TTL` and `AUDIT_TTL`](/guide/gateway/settings), and test with realistic load.

## Check the health of the process {#health}

| Endpoint      | Success | Use                                                                                                                              |
| ------------- | ------- | -------------------------------------------------------------------------------------------------------------------------------- |
| `GET /livez`  | 204     | The process runs. Use it to decide on a restart.                                                                                 |
| `GET /readyz` | 204     | The gateway can read its database and, with Hybrid, has a valid policy. Use it for the load balancer. The failure status is 503. |

The providers' state does not affect these results. [Requests and monitoring](/guide/gateway/monitoring) describes metrics, traces and alerts.

## Checklist for production

1. `MASTER_KEY` is in a secret manager, separate from the database backups.
2. The database has daily backups, and you tested a [restore](/guide/gateway/backup-upgrade#disaster).
3. TLS is active, and `/metrics` is not public.
4. The workspace has a [budget](/guide/gateway/policies#budgets), and each virtual key has limits.
5. [Health probes](/guide/gateway/routing#health) are on for providers with a model list. In version 0.7.1 and earlier, you also set `Failures` for the other providers.
6. [Alerts](/guide/gateway/monitoring#alerts) for budgets and incidents reach your team.
7. Applications do not automatically [retry](/guide/gateway/applications#retries) uncertain requests.

## Remove the gateway {#removal}

1. Switch your applications to another endpoint, and revoke the virtual keys.
2. Revoke the provider keys at each provider.
3. Stop the gateway, and remove the executable or the container image.
4. Delete the database and its backups if you no longer need the usage and audit records. Then delete the installation key.

## Next steps

- [Backup and upgrade](/guide/gateway/backup-upgrade)
- [Settings reference](/guide/gateway/settings)
