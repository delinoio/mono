---
"@servers/accounts-api": patch
"@servers/ownsand-api": patch
"@servers/sandrun-api": patch
---

Close the PostgreSQL session of the migration lock connection when the advisory unlock fails, so a pooled session never goes back to the pool while it holds the lock.
