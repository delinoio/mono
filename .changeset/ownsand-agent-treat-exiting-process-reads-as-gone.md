---
"ownsand-agent": patch
---

Treat a read of `/proc/<pid>` that fails with "no such process" because the Firecracker process exits during the read as an ended process, so the verification of a VM that stops at that moment no longer reports an unreadable `/proc`.
