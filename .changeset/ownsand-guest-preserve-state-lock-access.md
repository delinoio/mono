---
"ownsand-agent": patch
---

On Linux and macOS, the guest helper keeps its state directory lock usable across restarts, even when a restrictive umask masks owner access. It can also restore access to a legacy lock in a private state directory without replacing the lock file.
