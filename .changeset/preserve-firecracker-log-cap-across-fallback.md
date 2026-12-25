---
"ownsand-agent": patch
---

Keep `firecracker.log` within its 1 MiB cap when a log write from a failed memory restore completes after the cold-boot fallback opened the log.
