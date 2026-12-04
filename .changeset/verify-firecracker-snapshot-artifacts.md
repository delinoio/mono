---
"ownsand-agent": patch
---

Verify the artifact set of a Firecracker snapshot after the capture. A missing file or a size read failure now fails the snapshot, so no `READY` snapshot has a missing artifact or an understated size.
