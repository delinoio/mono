---
"accounts-api": patch
---

`ReportUsage` now rechecks suspension deadlines after waiting for billing account locks. If a linked organization reaches its deadline during the wait and the account remains unpaid, the response includes its persisted `SUSPENDED` status and updated sequence.
