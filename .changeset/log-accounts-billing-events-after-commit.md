---
"@servers/accounts-api": patch
---

Write the `billing_subscription_status_changed`, `billing_subscription_checkout_created` and `billing_low_balance` records only after their transaction commits, so a rolled-back change no longer leaves a log for state that was never stored.
