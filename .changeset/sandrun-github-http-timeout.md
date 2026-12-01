---
"sandrun-api": patch
---

Return `unavailable` when the GitHub HTTP client times out while the SandRun RPC is still active. Preserve caller cancellation and deadline errors.
