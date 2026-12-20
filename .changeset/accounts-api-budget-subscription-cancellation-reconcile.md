---
"@servers/accounts-api": patch
---

Give the billing worker's reconciliation of saved subscription cancellations a 20-second budget and a cursor that persists across passes, so candidates that are slow to lock no longer use the whole pass or block later candidates and tasks.
