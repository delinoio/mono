---
"@servers/ownsand-api": patch
---

Fix lease handover when the PostgreSQL session defaults to a stricter isolation level. Acquisition and release use Read Committed so they see lease changes committed while waiting for the advisory lock.
