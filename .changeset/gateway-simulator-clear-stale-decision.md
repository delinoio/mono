---
"@apps/gateway": patch
"@apps/console": patch
"delino-gateway": patch
---

Remove the earlier routing decision from the Gateway simulator when its key, alias or input changes, or when a new submission is rejected, so that it never appears beside inputs it does not belong to.
