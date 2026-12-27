---
"delino-gateway": patch
---

`delino-gateway account status NAME --test` now reports `usage_report` in `CheckedBy` when the usage report rejects the account and no test request is sent. Before, it reported `none`.
