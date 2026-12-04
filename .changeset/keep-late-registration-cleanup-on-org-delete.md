---
"sandrun-api": patch
---

Fail organization deletion with a retryable error when a late GitHub registration leaves runner cleanup pending, so the registration removal can still be retried.
