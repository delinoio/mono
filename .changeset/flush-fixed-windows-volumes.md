---
"ownsand-agent": patch
---

Before a Windows guest pauses, the guest helper now flushes fixed volumes mounted only at a directory. It flushes each fixed volume once, even if that volume has multiple mount paths.
