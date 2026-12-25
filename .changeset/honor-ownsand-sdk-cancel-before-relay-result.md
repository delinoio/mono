---
"ownsand-sdk": patch
---

Reject a pending `exec` or `attachExec` `wait()` with the caller's abort reason when the caller cancels while the relay stream cleans up after its terminal event, instead of returning the exit result.
