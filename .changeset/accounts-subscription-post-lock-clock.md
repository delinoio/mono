---
"@servers/accounts-api": patch
---

Use the clock sample that the handler takes after the billing account lock for the local writes of `StartSubscription`, `CancelSubscription` and `ResumeSubscription`, so the checkout, subscription rows and audit event of one mutation share one time. Provider timestamps and no-op paths are unchanged.
