---
title: PlanetScale Postgres Connections
description: Connection guide for PlanetScale Postgres
tags: planetscale, postgres, connections, ssl, troubleshooting
---

# PlanetScale Postgres Connections

Postgres docs: https://planetscale.com/docs/postgres/connecting

| Protocol | Standard Port | Pooled Port | SSL      |
| -------- | ------------- | ----------------------- | -------- |
| Postgres | 5432          | 6432 (PgBouncer)        | Required |

Credentials (roles) are branch-specific and cannot be recovered after creation.

## Connection String

`sslnegotiation=direct` is a libpq parameter that PostgreSQL 17 added. It needs a libpq or `psql` client of PostgreSQL 17 or newer. On an older client, use a PostgreSQL 17 or newer client. Do not remove `sslmode=verify-full` or `sslrootcert=system`: the endpoint still requires TLS.

```
postgresql://<user>:<password>@<host>.horizon.psdb.cloud:5432/<database>?sslmode=verify-full&sslrootcert=system&sslnegotiation=direct
```

Use port **6432** for PgBouncer (applications/OLTP).
Use port **5432** for DDL, admin tasks, and migrations.

## Troubleshooting

| Error | Fix |
| -------------------------------- | --------------------------------------- |
| `password authentication failed` | Check role format: `<role>.<branch_id>` |
| `too many clients already`       | Use PgBouncer (port 6432)               |
| `SSL connection is required`     | Add `sslmode=verify-full&sslrootcert=system` |
| `invalid connection option "sslnegotiation"` | The client is older than PostgreSQL 17 and rejects the option before it connects. Use a PostgreSQL 17 or newer `psql`/libpq. This is not an authentication or TLS failure. |

**Best practices:**
- Use the PlanetScale Postgres metrics page to monitor direct and PgBouncer connections
- Route OLTP traffic to port 6432 and reserve 5432 for admin/migrations.
- Run maintenance that changes session state (e.g. `SET default_transaction_read_only`) on port 5432 only. On 6432 (PgBouncer transaction pooling) a session `SET` of a parameter that PgBouncer does not track (for example `statement_timeout`, or `default_transaction_read_only` and `search_path` where your versions do not track them) leaks into other clients' connections. PgBouncer restores tracked parameters such as `application_name`, `client_encoding` and `TimeZone` per client, and `track_extra_parameters` adds deployment-specific ones; see [ps-connection-pooling.md](ps-connection-pooling.md#session-state-is-not-yours--do-not-set-on-port-6432). Use `SET LOCAL` for per-transaction settings.
- Avoid raising `max_connections` reactively instead of pooling.
