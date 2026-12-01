---
"sandrun-sdk": patch
---

Measure exec stream idle time with a monotonic clock. Apply retry backoff and preserve the original error when an exec stream rejects with `undefined`.
