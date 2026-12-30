---
"@apps/delidev": minor
---

Use Paddle for direct top-ups and remove Stripe links and bank confirmation prompts. Retry unresolved charges with the original idempotency key in replay-only mode. If Accounts cannot replay a charge, check your invoices before starting a separate top-up.
