---
"ownsand-api": patch
---

Reject R2 listing pages that include a continuation token with a missing or false truncation flag. Retry snapshot verification and clean-up when the listing fails.
