---
"ownsand-api": patch
---

Defer only the usage report that accounts-api rejects because the billing account balance would fall below its minimum. The reporter acknowledges the reports before it, sends the later reports without it, keeps the rejected outbox row with its original key and amounts, and retries it with bounded back-off until accounts-api accepts it.
