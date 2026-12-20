---
"@servers/ownsand-api": patch
---

Measure the lease takeover check and the written expiry after the instance holds the advisory lock, so an incumbent that expired during the wait is taken over on the first attempt.
