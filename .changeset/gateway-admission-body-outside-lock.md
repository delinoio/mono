---
"delino-gateway": patch
"@servers/gateway-api": patch
---

Read and measure inference request bodies outside the installation write lock so a large body does not delay other workspaces' state updates.
