---
"delino-gateway": patch
"@servers/gateway-api": patch
---

Keep a Realtime session open while either side sends frames. `IdleSeconds` no longer ends a session because the client is silent while the provider still streams.
