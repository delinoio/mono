---
"@servers/ownsand-api": patch
---

Reject a scheduled billing command whose publication reaches the hub after its lease period's confirmed expiry, so it queues no envelope after the lease ended.
