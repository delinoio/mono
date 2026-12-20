---
"ownsand-agent": patch
---

Retry the staging file cleanup of a finished guest write on each sweep while its finish receipt is retained, instead of waiting until the receipt expires.
