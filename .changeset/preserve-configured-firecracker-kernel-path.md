---
"ownsand-agent": patch
---

Boot the Firecracker kernel that validation selected. A configured kernel path with a symlink followed by `..` is now resolved physically, so cold boot no longer picks a different file than the readiness check.
