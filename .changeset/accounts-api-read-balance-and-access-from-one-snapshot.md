---
"@servers/accounts-api": patch
---

Read the membership, the balance and the credit grants of `GetBalance` from one read-only snapshot, so a concurrent billing account deletion cannot return the access of the live account with the balance of the deleted one.
