---
"sandrun-api": patch
---

Stop a queued request that a bound runner already covers from also consuming a waiting runner of its pool, so another queued request no longer triggers a spurious runner reservation.
