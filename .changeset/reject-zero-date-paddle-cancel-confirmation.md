---
"@servers/accounts-api": patch
---

Reject a scheduled Paddle cancellation when the effective date or the billing period end is missing or zero, so two zero dates no longer confirm it.
