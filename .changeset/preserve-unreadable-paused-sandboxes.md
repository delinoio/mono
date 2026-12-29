---
"ownsand-agent": patch
---

Keep paused sandboxes when a file access error prevents the agent from reading the saved memory files or their record. This includes read failures during the Firecracker jail copy and Virtualization.framework load before guest start. The caller can retry the resume after the files become readable.
