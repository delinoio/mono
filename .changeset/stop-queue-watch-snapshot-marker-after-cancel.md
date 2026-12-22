---
"@servers/sandrun-api": patch
---

Stop `WatchQueue` from sending `snapshot_complete` or any other event after the stream context is canceled. A ready initial read result can win the select over cancellation, so the send boundary now returns the context error. Rotation still ends the stream with an OK status.
