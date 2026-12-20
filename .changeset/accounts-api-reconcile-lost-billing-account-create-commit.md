---
"@servers/accounts-api": patch
---

Return the original billing account when the commit reply of `CreateBillingAccount` is lost after PostgreSQL committed, so the owner membership and one audit event match the response and a retry cannot create a second account. A commit that rolled back still returns `internal` and leaves no account.
