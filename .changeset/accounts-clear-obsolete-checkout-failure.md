---
"@apps/accounts": patch
---

Clear a settled checkout failure from the subscription card once a successful subscription read removes the action that can retry it, except an `AlreadyExists` failure that explains the stored subscription.
