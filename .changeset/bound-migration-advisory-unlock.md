---
"accounts-api": patch
"ownsand-api": patch
"sandrun-api": patch
---

Bound the release of the startup migration advisory lock to 10 seconds, so a stalled database connection no longer blocks startup shutdown. A failed release discards the connection, which frees the lock.
