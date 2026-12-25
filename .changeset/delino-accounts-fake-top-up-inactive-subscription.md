---
"@apps/delino-accounts": patch
---

Make the billing test fake reject a new top-up with `failed_precondition` when the subscription is not active, like the Accounts API.
