---
"ownsand-agent": patch
"@servers/ownsand-api": patch
---

Keep the root file system frozen through Firecracker OUTBOUND pauses and disk-only captures. Reject captures without a confirmed durable pause. Disk-only captures require a Linux guest image with root file system freeze support.

Classify the guest disk control RPCs as non-billable.
