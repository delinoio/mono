---
"ownsand-agent": patch
---

Make Firecracker `Delete` and `Close` cancel and wait for an in-flight create before they stop the VM, so that a child that the launcher started but the create had not yet published is stopped and confirmed before the VM directory is removed.
