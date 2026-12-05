---
"sandrun-api": patch
---

Recheck the caller's membership under a row lock when an invitation is revoked. A member who was removed or demoted at the same time can no longer revoke an invitation.
