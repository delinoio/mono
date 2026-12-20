---
"@servers/sandrun-api": patch
---

Keep the error chain of a vendor event stream callback error that wraps a `*url.Error`, and redact URLs only from connection and response-body errors.
