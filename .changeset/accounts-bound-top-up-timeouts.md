---
"@servers/accounts-api": patch
---

Limit the time the billing worker spends on stale top-ups so slow Polar lookups leave time for credit expiry and other maintenance. Check stale top-ups before credit expiry so a lock on an unrelated account cannot delay the timeout task in the same pass.
