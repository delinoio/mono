---
"@delino/accounts-protos": patch
---

Document that usage is deducted below zero only down to the exact signed balance floor, where `ReportUsage` rejects a report atomically with `failed_precondition`, and that `CreateTopUp` needs an `ACTIVE` subscription only for a new charge, not for the replay of a recorded top-up.
