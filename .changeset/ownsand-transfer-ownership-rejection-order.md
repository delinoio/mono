---
"@servers/ownsand-api": patch
---

Check the owner role before the target user ID in `TransferOwnership`, so a caller who is not the owner gets `permission_denied` also for a malformed target.
