---
"@servers/accounts-api": patch
---

Reject Unicode white space and product names that are not the documented lowercase names (such as `ownſand` or `OWNSAND`) in `PRODUCT_ACCESS_CLIENTS`. The server now exits at startup for such a value instead of mapping the client.
