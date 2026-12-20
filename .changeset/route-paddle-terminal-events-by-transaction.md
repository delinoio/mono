---
"@apps/delino-accounts": patch
---

Keep the close callback of each Paddle checkout until its own closed or completed event, so a later checkout does not drop the billing refresh of an earlier one.
