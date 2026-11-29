---
"accounts-api": patch
---

A verified Paddle payment failure updates a timed-out manual top-up. Retrying with the same idempotency key within the replay window returns `failed_precondition` without another charge or failure notice.
