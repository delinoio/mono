---
"@servers/ownsand-api": patch
---

Count and log each usage row that a reporter acknowledges before a rejected report in `ownsand_billing_usage_reports_total` and `billing_usage_reported`, with a new `unavailable` result because the rejection carries no per-row Accounts result, and report the rows that the attempt actually acknowledged in `acknowledged_before`.
