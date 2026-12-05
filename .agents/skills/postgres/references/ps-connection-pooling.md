---
title: PgBouncer Connection Pooling
description: Pooling setup guide
tags: postgres, pgbouncer, connection-pooling, performance, transactions
---

# Connection Pooling with PgBouncer

PlanetScale provides PgBouncer for connection pooling. Connect on port `6432` instead of `5432`.

## When to Use PgBouncer (Port 6432)

All OLTP application workloads: web apps, APIs, high-concurrency read/write operations.

## When to Use Direct Connections (Port 5432)

- Schema changes (DDL)
- Analytics, reporting, batch processing
- Session-specific features (such as `LISTEN`, temporary tables that persist across transactions, and session variables)
- ETL, data streaming, `pg_dump`
- Long-running admin transactions

## PgBouncer Types

PlanetScale offers three PgBouncer options. All use port `6432`.

| Type | Runs On | Routes To | Key Trait |
| ---- | ------- | --------- | --------- |
| **Local** | Same node as primary | Primary only | Included with every database; no replica routing |
| **Dedicated Primary** | Separate node | Primary | Connections persist through resizes, upgrades, and most failovers |
| **Dedicated Replica** | Separate node | Replicas | Read-only traffic; supports AZ affinity for lower latency |

- **Local PgBouncer** — use same credentials as direct, just change port to `6432`. Always routes to primary regardless of username.
- **Dedicated Primary** — runs off-server for improved HA. Use for production OLTP write traffic.
- **Dedicated Replica** — runs off-server for read-heavy workloads. Supports AZ affinity to prefer same-zone replicas. Multiple can be created for capacity or per-app isolation.

To connect to a dedicated PgBouncer, append `|pgbouncer-name` to the username (e.g., `postgres.xxx|write-pool` or `postgres.xxx|read-bouncer`).

## Transaction Pooling Limitations

PlanetScale PgBouncer uses **transaction pooling mode**. It supports these operations:

- `NOTIFY` to send a notification. Use a direct connection for the listener.
- Temporary tables declared with `ON COMMIT DROP`. Create and use the table in the same transaction.

These features require session state and are unavailable in transaction pooling:

- SQL-level `PREPARE` across transactions. PgBouncer supports protocol-level named prepared statements across transactions only when `max_prepared_statements` is nonzero (PlanetScale defaults to `200`).
- Temporary tables that persist across transactions (`ON COMMIT PRESERVE ROWS` or `ON COMMIT DELETE ROWS`)
- `LISTEN` for receiving notifications
- Session-level advisory locks
- `SET` commands persisting beyond a transaction

## Session State Is Not Yours — Do Not `SET` on Port 6432

PgBouncer reuses server connections across clients. PgBouncer tracks a set of server parameters per client and restores them whenever that client becomes active. By default these include `application_name`, `client_encoding`, `DateStyle`, `IntervalStyle` and `TimeZone`. The `track_extra_parameters` setting adds deployment-specific parameters. PgBouncer can track only parameters that Postgres reports to the client, so the tracking of some parameters depends on the PostgreSQL and PgBouncer versions: the current PgBouncer default list also includes `default_transaction_read_only` (reported by Postgres 14 and later) and `search_path` (reported by Postgres 18 and later, or by an extension that reports it), but older PgBouncer releases may not list them. [PgBouncer `track_extra_parameters`](https://www.pgbouncer.org/config.html#track_extra_parameters)

A session-level `SET` of any other parameter, such as `statement_timeout`, **survives your transaction and leaks into the next client's session** on that connection. The same leak happens for a parameter that PgBouncer lists as tracked but that your server version does not report. Do not rely on tracking for session state that your application depends on, unless you have confirmed the PgBouncer version, the Postgres version and the `track_extra_parameters` value of your deployment. `SET LOCAL` does not outlive the transaction.

The classic poisoning case: maintenance sets `default_transaction_read_only = on` on `6432`. If the parameter is not tracked in your deployment, the pooler returns that backend to the pool. The next unrelated application connection inherits a **read-only** database, and writes start failing with no config change to explain it.

**Rule:** Never run session-level `SET`, `SET SESSION`, or `SET default_transaction_read_only` on port `6432`. For anything that changes session state that PgBouncer does not track — read-only mode, `search_path`, `statement_timeout` — connect on `5432` directly. If a pooled query genuinely needs a setting, scope it with `SET LOCAL` inside the transaction so it dies with the transaction. Tracked parameters such as `application_name`, `client_encoding` and `TimeZone` are the exception that PgBouncer restores per client, but prefer `SET LOCAL` for them too when you have not confirmed the tracking behavior of your deployment.

## Recommended Patterns

- Size pools from observed concurrency, query memory behavior, and connection limits.
- Keep pooled app traffic on `6432` and reserve direct connections for DDL/admin/long-running jobs.

## Avoid Patterns

- Avoid setting pool size with only `CPU_cores * N` while ignoring query-memory amplification.
- Avoid running session-dependent workflows through transaction pooling.
- Never run session-level `SET` (especially `default_transaction_read_only`, `search_path` or `statement_timeout`, which PgBouncer may not track) on `6432` — the setting can leak to the next pooled client. Use port `5432` for maintenance, or `SET LOCAL` scoped to one transaction. Parameters that PgBouncer tracks (for example `application_name`, `client_encoding`, `TimeZone`) are restored per client.

## Connecting

For each command, enter your database password when `psql` prompts you.

`sslnegotiation=direct` needs a `psql`/libpq client of PostgreSQL 17 or newer. An older client fails with `invalid connection option "sslnegotiation"` before it connects. Use a PostgreSQL 17 or newer client. Keep `sslmode=verify-full` and `sslrootcert=system`.

```bash
# Local PgBouncer (same credentials, port 6432)
psql -W 'host=xxx.horizon.psdb.cloud port=6432 user=postgres.xxx dbname=mydb sslnegotiation=direct sslmode=verify-full sslrootcert=system'

# Dedicated primary PgBouncer (append |pgbouncer-name to user)
psql -W 'host=xxx.horizon.psdb.cloud port=6432 user=postgres.xxx|write-pool dbname=mydb sslnegotiation=direct sslmode=verify-full sslrootcert=system'

# Dedicated replica PgBouncer (append |pgbouncer-name to user)
psql -W 'host=xxx.horizon.psdb.cloud port=6432 user=postgres.xxx|read-bouncer dbname=mydb sslnegotiation=direct sslmode=verify-full sslrootcert=system'
```

Docs: https://planetscale.com/docs/postgres/connecting/pgbouncer
