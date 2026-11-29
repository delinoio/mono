---
"ownsand-api": patch
---

Close an OwnSand agent channel at its heartbeat deadline even when a database operation is waiting. Stop routing commands to the expired channel immediately.
