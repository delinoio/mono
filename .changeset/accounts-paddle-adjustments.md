---
"@servers/accounts-api": patch
---

Process Paddle reversals from their own queue. Restore credit only for recorded chargebacks on the same transaction and keep refunds separate.
