---
"@servers/accounts-api": patch
"@servers/gateway-api": patch
"@servers/ownsand-api": patch
"@servers/sandrun-api": patch
---

Stop at startup when `OTEL_RESOURCE_ATTRIBUTES` has an empty attribute key or a value that is not valid UTF-8 after percent decoding. Before, the server started and silently lost the entry or the resource metadata series.
