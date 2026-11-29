---
"accounts-api": patch
---

Use Read Committed for Accounts transactions so a usage report can see an overlapping billing link that commits while the report waits.
