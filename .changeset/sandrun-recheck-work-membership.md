---
"@servers/sandrun-api": patch
---

Lock and recheck the caller's membership before canceling a request or deleting a runner or dev session. If a membership change commits first, the write uses the new permissions.
