---
"delino-gateway": patch
"@servers/gateway-api": patch
---

Check each input of an embeddings `input` array against the route's context window instead of the total token count, so a batch of individually valid inputs is no longer refused with `context_limit`. The whole batch is still billed and counted against the token quota.
