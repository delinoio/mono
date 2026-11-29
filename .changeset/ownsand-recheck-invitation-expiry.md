---
"ownsand-api": patch
---

Check invitation expiry after locking the rows during member removal or demotion. Invitations that expire while the membership change waits receive no revocation timestamp or audit event.
