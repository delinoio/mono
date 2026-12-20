---
"@servers/accounts-api": patch
---

Leave a credit grant eligible for an expiry reminder when its credit is consumed before the reminder job locks it, so credit restored by a chargeback reversal still gets a reminder.
