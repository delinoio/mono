---
"@servers/ownsand-api": patch
---

Keep the result of a completed audit lookup when OwnSand reconciles an organization deletion or ownership transfer whose COMMIT outcome is unknown. A failure that ends the read-only recovery transaction no longer turns a committed mutation into an internal error that skips its device removal notifications and immediate billing unlink, and it no longer hides a rolled back mutation behind an unresolved outcome.
