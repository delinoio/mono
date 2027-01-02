---
"@servers/gateway-api": patch
"delino-gateway": patch
---

Emit `net/http` internal errors, including recovered handler panics, at error level through the default structured logger so they reach error reports.
