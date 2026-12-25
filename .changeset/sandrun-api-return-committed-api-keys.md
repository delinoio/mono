---
"@servers/sandrun-api": patch
---

Return the created personal API key and its secret from `CreateApiKey` when the database commit reply is lost but PostgreSQL reports the transaction as committed. An aborted transaction returns `unavailable`, and an unknown outcome returns `internal` without a secret.
