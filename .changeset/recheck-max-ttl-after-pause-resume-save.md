---
"ownsand-agent": patch
---

Recheck the maximum TTL after the pause or resume record is saved, so that a deadline that passes during the save aborts the command and sends no new `PAUSED` or `RUNNING` update.
