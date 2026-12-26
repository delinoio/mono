---
"ownsand-agent": patch
---

On Linux, `ownsand-agent` waits for the whole exit deadline of a Firecracker process. A process that exits in the last millisecond of the wait no longer makes a delete or an offline reset fail.
