---
"@apps/delino-gateway": patch
"@apps/delino-gateway-cloud": patch
"delino-gateway": patch
---

Show `Error` on Provider keys for a key whose latest attempt failed, and do not count it as active. A key in cooldown also shows the cause: too many requests, a rejected key or a used-up quota.
