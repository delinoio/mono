---
"sandrun-api": patch
---

Exit successfully when a stop cancels automatic database migration after the migration transaction was already rolled back. The service no longer reports this shutdown as a startup failure.
