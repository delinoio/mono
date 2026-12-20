---
"ownsand-sdk": patch
---

`Sandbox.waitUntilStable()` now keeps the cancellation signal that the call received. A change to `options.signal` while the poll waits no longer replaces it, so the abort rejects with its exact reason and the wait sends no extra poll.
