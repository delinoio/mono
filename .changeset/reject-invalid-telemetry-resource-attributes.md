---
"@servers/accounts-api": patch
"@servers/gateway-api": patch
"@servers/ownsand-api": patch
"@servers/sandrun-api": patch
---

Stop at startup when `OTEL_RESOURCE_ATTRIBUTES` has an empty attribute key. Before, the server started and silently lost the entry.
