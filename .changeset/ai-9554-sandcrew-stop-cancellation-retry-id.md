---
"@apps/console": patch
---

Reuse the cancellation ID when Stop is retried on the same SandCrew turn after a timeout or another unconfirmed reply, so the service deduplicates the request.
