---
"@apps/delino-gateway": patch
"@servers/gateway-api": minor
"delino-gateway": minor
---

Price cache writes and context tiers separately, and keep manual model values when a provider sync reports different ones. `model.set` accepts `CachedUSD`, `CacheWriteUSD`, `Tiers` and `Clear`.
