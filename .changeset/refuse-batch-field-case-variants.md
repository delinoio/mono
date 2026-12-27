---
"delino-gateway": patch
"@servers/gateway-api": patch
---

Refuse a batch input line whose body spells a field that the gateway reads in another letter case, such as `Messages` or `MAX_TOKENS`, so that the batch reservation does not miss its input or output limit.
