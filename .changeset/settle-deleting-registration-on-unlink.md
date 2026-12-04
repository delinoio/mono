---
"sandrun-api": patch
---

Settle the pending GitHub registration of an unbound deleting runner before unlink removes the installation link. A retryable GitHub failure now fails the unlink and keeps the cleanup retry instead of deleting the sandbox.
