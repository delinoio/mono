---
"@servers/accounts-api": patch
---

Queue the low-balance notice when a refund or chargeback of a metadata-only
purchase removes no credit because the due credit expired first.
