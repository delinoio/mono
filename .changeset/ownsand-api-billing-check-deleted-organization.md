---
"ownsand-api": patch
---

Return `not_found` instead of a billing `resource_exhausted` error when a billing-gated RPC races with the deletion of its organization and the deletion commits between the authorization and the billing check.
