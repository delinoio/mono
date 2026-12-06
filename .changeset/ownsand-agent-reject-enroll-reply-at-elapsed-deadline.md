---
"ownsand-agent": patch
---

Reject an enrollment reply that arrives at or after the enrollment or caller deadline even when the deadline timer has not published the context error yet, so the command reports the deadline error and writes no completion.
