---
"delino-gateway": patch
"@servers/gateway-api": patch
---

Rebuild multipart upload bodies from the validated fields before forwarding them, so that a provider reads the same fields that the Gateway checked.
