---
"@servers/ownsand-api": patch
---

Fail unfinished snapshot exports after seven days and clean up their uploaded parts. Retry on another eligible agent channel when available. If every connected holder has a timed-out channel for the snapshot, request one reconnect.
