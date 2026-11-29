---
"accounts-api": minor
---

Add the optional `DIRECT_DATABASE_URL` setting. When it is set, startup migrations connect to it, and `DATABASE_URL` can point to a transaction pooler such as PgBouncer. To use PlanetScale PgBouncer, set `DATABASE_URL` to the PgBouncer endpoint on port `6432` and `DIRECT_DATABASE_URL` to the direct primary endpoint on port `5432`. Without `DIRECT_DATABASE_URL`, the server uses `DATABASE_URL` for everything, as before.
