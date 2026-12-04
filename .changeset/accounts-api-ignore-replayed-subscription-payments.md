---
"accounts-api": patch
---

Ignore a repeated completion of an applied subscription payment that arrives in a new webhook event, so it no longer recovers a `PAST_DUE` subscription or clears the nonpayment time. A payment of another transaction still recovers the subscription.
