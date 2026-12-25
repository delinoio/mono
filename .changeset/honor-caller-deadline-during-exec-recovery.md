---
"sandrun-cli": patch
---

Stop the exec stream recovery at the caller's absolute deadline, even before the context reports the expiry. The SDK now sends no continuation request after the deadline, and a terminal initial status that arrives at or after the deadline returns an `*ExecStreamError` with the exec ID and offsets.
