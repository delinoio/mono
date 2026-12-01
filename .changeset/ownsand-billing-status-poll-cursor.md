---
"ownsand-api": patch
---

Reject nonempty billing status pages that do not advance the cursor without marking the poll complete. Preserve the latest successful poll start time when workers finish out of order.
