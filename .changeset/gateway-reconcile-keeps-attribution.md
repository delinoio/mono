---
"delino-gateway": patch
"@servers/gateway-api": patch
---

A usage record that `usage.reconcile` rebuilds after a crash now keeps the customer, tags and route price of the request, so customer and tag usage queries include it and a free route still requires a charge of 0. Requests that an earlier version dispatched stay without these facts.
