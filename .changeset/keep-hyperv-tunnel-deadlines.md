---
"ownsand-agent": patch
---

Fix read and write deadlines on the Hyper-V network tunnel: start no I/O after a deadline, report a deadline or a close as such, and keep I/O buffers pinned until the operation completes.
