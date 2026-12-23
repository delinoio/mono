---
"@servers/accounts-api": patch
---

Keep a chargeback reversal that the previous release stores while the upgrade moves pending reversals (migration 00018). Startup migrations now run at the Repeatable Read isolation level.
