---
"ownsand-api": patch
---

Keep the deferred sandbox deletes of channels that an interrupted drain pass had not reached yet, and keep deletes that were stored for a channel while the pass held its queue, so a lease loss or cancellation in the middle of a pass no longer drops pending deletes.
