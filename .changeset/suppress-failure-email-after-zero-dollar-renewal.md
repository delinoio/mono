---
"accounts-api": patch
---

Treat a fully discounted renewal that completed as a completed payment, so a later failure of the same transaction queues no payment-failed email and a queued email is abandoned.
