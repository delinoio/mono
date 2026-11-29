---
"sandrun-cli": patch
---

Discard exec events received at or after the Go SDK's recovery deadline. Preserve the last acknowledged output offsets and the retryable error so callers can attach again.
