---
"ownsand-api": minor
---

Add the optional `DIRECT_DATABASE_URL` setting. When it is set, the server opens a second pool on it for the sandbox ordering locks and startup migrations, and `DATABASE_URL` can point to a transaction pooler such as PgBouncer. To use PlanetScale PgBouncer, set `DATABASE_URL` to the PgBouncer endpoint on port `6432` and `DIRECT_DATABASE_URL` to the direct primary endpoint on port `5432`. The `pool_max_conns` of `DIRECT_DATABASE_URL` bounds the ordering locks of an instance. Without `DIRECT_DATABASE_URL`, the server uses `DATABASE_URL` for everything, as before.
