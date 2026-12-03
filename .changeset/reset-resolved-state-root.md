---
"ownsand-agent": patch
---

Resolve the state directory like startup in reset, so the enrollment lock, the Firecracker VM stop and the deletion address the same physical directory when the path has a symlinked parent or `..`.
