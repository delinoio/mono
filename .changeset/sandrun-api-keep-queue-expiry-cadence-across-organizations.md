---
"@servers/sandrun-api": patch
---

Expire overdue queued requests in a dispatcher loop of its own, so one organization's long sandbox creates no longer delay the queue expiry of other organizations beyond the 15-second pass interval.
