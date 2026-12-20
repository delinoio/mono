---
"@servers/sandrun-api": patch
---

Log a daily job failure that is not a cancellation error once, even when it coincides with a shutdown, and keep job errors that are the cancellation itself silent.
