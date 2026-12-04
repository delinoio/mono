---
"sandrun-api": patch
---

Read the queued demand after the warm profile lock is held, so a request that commits while a warm reservation waits for that lock gets capacity before a warm runner.
