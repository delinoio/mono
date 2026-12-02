---
"sandrun-sdk": patch
---

Keep the Connect status and sanitized message of a transport error when its `cause` cannot be read, instead of replacing the error with the failure of the cause getter.
