---
"sandrun-api": patch
---

Recheck invitation expiry after the row-lock wait when a membership change revokes the creator's pending invitations, so an invitation that expired during the wait is no longer revoked or audited.
