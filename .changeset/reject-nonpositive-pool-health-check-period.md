---
"accounts-api": patch
"ownsand-api": patch
"sandrun-api": patch
---

Reject a `pool_health_check_period` of zero or less in the database URL at startup with a clear error. Before, the pool panicked in a background goroutine.
