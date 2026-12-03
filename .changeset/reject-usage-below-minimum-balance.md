---
"accounts-api": patch
---

Reject a usage report whose deduction would take the balance below the minimum signed 64-bit micro-USD value with `failed_precondition` and a `UsageReportRejection` detail that names the report index, instead of an internal error. The rejected report leaves no stored report, ledger entry or balance change, and a retry after credit deducts it once.
