---
"delino-gateway": minor
"@apps/delino-docs": patch
---

Bind provider secret references to an approved provider origin. **Breaking:** add `Origin`, the origin of the provider's base URL, to every `SECRET_STORES` entry with the purpose `provider`. Until you add it, the gateway does not read that secret.
