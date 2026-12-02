---
"accounts-api": patch
---

Keep a manual top-up retry on the original top-up when another request reuses the same idempotency key after the replay window ends while the retry waits for the account lock.
