---
"@apps/sandrun": patch
---

Reject ASCII control characters in the authority of `PUBLIC_API_ORIGIN` and `PUBLIC_LOGTO_ENDPOINT`, so a trailing control character can no longer hide an empty explicit port.
