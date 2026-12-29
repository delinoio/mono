---
"delino-gateway": patch
"@servers/gateway-api": patch
---

Keep the budget reservation for a background OpenAI response until a retrieval or cancellation reports usage or an operator reconciles the create request. Settle the original request at its admission rates and release concurrency as soon as the create returns.
