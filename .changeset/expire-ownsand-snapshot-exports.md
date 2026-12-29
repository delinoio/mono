---
"@servers/ownsand-api": patch
---

Fail unfinished snapshot exports after seven days and clean up their uploaded parts. A retry on the timed-out attempt's channel requests an agent reconnect before another attempt can start.
