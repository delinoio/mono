---
"@servers/sandrun-api": patch
---

Return the one-time secret of a SandRun invitation when PostgreSQL committed `CreateInvitation` but the commit reply was lost. A transaction that PostgreSQL reports as aborted returns a retryable error. An unresolved outcome returns an error without the secret.
