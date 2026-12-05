---
"accounts-api": patch
"ownsand-api": patch
"sandrun-api": patch
---

Close the PostgreSQL session of the migration lock connection when the advisory unlock fails, so a pooled session never goes back to the pool while it holds the lock.
