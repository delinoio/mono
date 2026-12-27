---
"@servers/ownsand-api": patch
---

Count a `ReportUsage` request that `accounts-api` rejected for the balance minimum in `ownsand_billing_usage_report_failures_total` even when the update that acknowledges the rows before the rejected row fails.
