---
"@servers/accounts-api": patch
---

Return `canceled` or `deadline_exceeded`, and write no `auth_rejected` record, when a caller leaves while it waits for the Logto key set refresh, instead of `unauthenticated`.
