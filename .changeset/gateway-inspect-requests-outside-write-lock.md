---
"delino-gateway": patch
"@servers/gateway-api": patch
---

Inspect request content outside the installation write lock so other requests and state updates can proceed. Recheck the active guard policies before committing admission.
