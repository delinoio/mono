---
"ownsand-api": patch
---

Keep the billing link attempt and its original reconciliation deadline when a gateway rejects the Accounts request. Return `unavailable` so the caller can retry.
