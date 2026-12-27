---
"@servers/ownsand-api": patch
---

Delete and log the expired pending revocations when a revocation event (revoked API key, ended membership, deleted sandbox or organization) sends new revocations, instead of leaving them for the next periodic sweep or `OpenSession`.
