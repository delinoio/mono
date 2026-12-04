---
"sandrun-api": patch
---

Log `server_shutdown_completed` only after the public and metrics listeners both end without an error. A metrics listener failure or a failed drain no longer produces the completion record.
