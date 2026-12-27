---
"delino-gateway": patch
"@servers/gateway-api": patch
---

Let a provider model that the Gateway marked unhealthy recover without a probe: after a cooldown, one request tries the model again.
