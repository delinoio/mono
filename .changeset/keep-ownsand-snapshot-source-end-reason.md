---
"ownsand-agent": patch
---

Restore the saved record of a sandbox when its VM exits while a failed snapshot's pause record is saved, so a restart after a failed termination save keeps `IDLE_TTL_EXPIRED` instead of reporting `LOST_ON_DEVICE`.
