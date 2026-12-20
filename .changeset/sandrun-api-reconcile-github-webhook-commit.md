---
"@servers/sandrun-api": patch
---

Treat a GitHub webhook delivery whose COMMIT reply was lost but that PostgreSQL committed as processed, so SandRun answers 204 and runs its follow-up work once.
