---
"@servers/accounts-api": patch
---

Read the access check and the ledger page of `ListLedgerEntries` from one database snapshot. Before, a request that overlapped the deletion of a billing account could return the entries of the deletion with the access of the live account.
