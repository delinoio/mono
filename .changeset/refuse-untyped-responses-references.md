---
"delino-gateway": patch
"@servers/gateway-api": patch
---

Reject stored Responses item references with a missing or null type before sending requests to the provider. Inline messages and replayed typed items remain supported.
