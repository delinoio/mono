---
"sandrun-api": patch
---

Return `canceled` or `deadline_exceeded` when the caller's request ends while it waits for a Logto signing key, instead of `unauthenticated`. Invalid tokens still return `unauthenticated`.
