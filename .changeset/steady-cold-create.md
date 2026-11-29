---
"sandrun-api": patch
---

Record a rejected cold sandbox create and its start attempt in one transaction. If the transaction rolls back, retry with the stored runner and idempotency key.
