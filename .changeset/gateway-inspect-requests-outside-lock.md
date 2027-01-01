---
"delino-gateway": patch
"@servers/gateway-api": patch
---

Inspect requests outside the installation write lock so other requests and management changes can proceed during inspection. Apply the current guard policies before dispatch.
