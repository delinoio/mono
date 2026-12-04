---
"sandrun-api": patch
---

Reject PlanetScale transaction-pooled database endpoints at startup, but only for the effective session endpoint: `DIRECT_DATABASE_URL` when it is set, otherwise `DATABASE_URL`. Use a direct primary endpoint there to keep the PostgreSQL session that holds the organization deletion lock.
