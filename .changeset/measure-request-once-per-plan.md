---
"delino-gateway": patch
"@servers/gateway-api": patch
---

Measure the body once when planning an inference request across multiple routes. Apply each route's own token estimation settings and rates to the measured input.
