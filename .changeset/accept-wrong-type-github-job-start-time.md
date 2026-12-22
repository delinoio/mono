---
"@servers/sandrun-api": patch
---

Use the processing time when a GitHub job update has a `started_at` value that is not a string, instead of rejecting the delivery.
