---
"@servers/accounts-api": patch
"@apps/accounts": patch
"@delino/accounts-protos": patch
---

A top-up retry no longer starts a second charge when it reaches Accounts after the replay window. **Retry top-up** now only returns the outcome of the first request, and says so when there is nothing left to retry. Use **Make another top-up** to buy credits again.
