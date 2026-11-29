---
"sandrun-api": minor
---

Add the optional `DIRECT_DATABASE_URL` setting. When it is set, startup migrations and the dedicated connections for organization deletion, GitHub surplus checks and GitHub unlink retirement connect to it, and `DATABASE_URL` can point to a transaction pooler such as PgBouncer. The `ownsand-rollback` command reads it too. Startup rejects a PlanetScale PgBouncer endpoint in `DIRECT_DATABASE_URL`, and in `DATABASE_URL` only when `DIRECT_DATABASE_URL` is unset. Without `DIRECT_DATABASE_URL`, the server uses `DATABASE_URL` for everything, as before. The deployment rollback guard also compares `DIRECT_DATABASE_URL` between the SandRun containers.
