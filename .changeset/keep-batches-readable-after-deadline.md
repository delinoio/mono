---
"delino-gateway": patch
"@servers/gateway-api": patch
---

Keep batches readable after their provider processing deadline so that a later status or list read can settle reported usage, including usage from expired batches. Configured resource access limits and file expiry still apply.
