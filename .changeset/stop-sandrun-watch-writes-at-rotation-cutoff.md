---
"@servers/sandrun-api": patch
---

`WatchQueue` no longer starts an event write at or after the stream rotation cutoff when the deadline timer has not fired yet.
