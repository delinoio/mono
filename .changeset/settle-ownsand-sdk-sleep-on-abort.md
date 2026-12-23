---
"ownsand-sdk": patch
---

Reject a system clock sleep with the signal's reason when its signal aborts, also when an earlier abort listener on the same signal stops the event propagation. The sleep previously waited for its timer and then fulfilled.
