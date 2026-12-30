---
"@servers/ownsand-api": patch
---

Always record an owner unlink before contacting Accounts so a worker can finish it after a lost reply or restart. Remove the rollout setting `BILLING_WRITE_OWNER_UNLINKS`.
