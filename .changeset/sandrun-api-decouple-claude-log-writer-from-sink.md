---
"@servers/sandrun-api": patch
---

Keep the Claude agent exit signal and restart backoff independent of a stalled output sink so a blocked log write can no longer delay shutdown.
