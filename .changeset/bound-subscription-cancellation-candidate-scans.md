---
"@servers/accounts-api": patch
---

The billing worker now stops a slow list of saved subscription cancellations when the time budget of that task ends, so later billing tasks can start.
