---
"@apps/delino-accounts": patch
---

Resume automatic paging of the billing lists after a refresh that replaces an active continuation request with identical data. The usage summary, ledger and invoices show-more buttons also stop requesting a cursor that the list already used and keep the loaded rows with a retry that restarts from the first page.
