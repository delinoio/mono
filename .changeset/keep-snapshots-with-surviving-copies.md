---
"@servers/ownsand-api": patch
---

Keep a snapshot and its templates when its original device reconnects without it but another device holds a registered imported copy. The server detaches the missing original instead of deleting the snapshot. An export attempt that ran on the missing original fails, so you can retry it on the other device.
