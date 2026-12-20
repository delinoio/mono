---
"sandrun-cli": patch
---

Make the Go SDK honor the caller's absolute deadline before the context reports it. Exec and attach discard an event that arrives at or after the deadline instead of returning it as a result, and the queue watch starts no event or gap callback after the deadline.
