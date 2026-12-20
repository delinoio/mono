---
"@servers/ownsand-api": patch
---

Retry a database transaction after pgx reports a closed connection while it reads the reply, which pgx 5.13 no longer marks as safe to retry.
