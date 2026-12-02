---
"sandrun-api": patch
---

Recheck queued demand in the warm reservation transaction, so a request that was queued after the dispatcher read the queue gets capacity before a warm runner.
