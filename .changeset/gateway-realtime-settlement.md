---
"delino-gateway": patch
"@servers/gateway-api": patch
---

Keep the provider reservation for a normally closed Realtime session on a priced route until its charge is reconciled. Release the reservation when the client WebSocket upgrade is rejected before any frames are relayed.
