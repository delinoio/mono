---
"@apps/console": patch
---

Discard an OwnSand enrollment token revocation queued while offline when its confirmation closes, so a reconnect does not send an obsolete revocation.
