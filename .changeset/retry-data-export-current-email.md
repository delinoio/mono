---
"@servers/accounts-api": patch
---

Send retried personal data exports to the current primary email. When the address changes, clear the previous recipient and payload, retain the previous request's rate limit slot, and create a replacement when the rate limit allows it.
