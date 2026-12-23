---
"@servers/ownsand-api": patch
---

Retire a pending usage flush batch that reaches the flush receipt retention (minus a 1-hour safety margin) with a `billing_usage_flush_batch_expired` error log instead of applying it again, so a committed batch whose acknowledgement was lost and whose receipt the janitor deleted is never counted twice.
