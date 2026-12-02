---
"accounts-api": patch
---

`accounts-api` now waits for a committed manual top-up to finish its Paddle charge and record the outcome before it closes the database during shutdown. Before, a charge that was still with Paddle when the 10-second public drain ended could lose its response, and a repeated idempotency key stayed unavailable until a webhook resolved the top-up. A manual top-up that starts after the drain began now returns an unavailable error.
