---
"ownsand-agent": patch
---

Keep the read marker of a read that was still open when the guest helper restarted, fail a read whose marker lookup errors, remove a marker whose publication failed, and keep read snapshots usable under a restrictive umask.
