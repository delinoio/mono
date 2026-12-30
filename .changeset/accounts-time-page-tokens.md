---
"@servers/accounts-api": minor
---

Billing account, manageable billing account, invitation and ledger lists now reject page tokens that contain only an ID. Restart these lists from the first page if a saved token lacks the creation time.
