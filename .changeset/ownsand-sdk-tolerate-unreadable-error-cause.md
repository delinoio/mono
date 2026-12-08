---
"ownsand-sdk": patch
---

Tolerate an error cause that cannot be read during billing detection. `isBillingError` now returns `false` instead of throwing the getter's exception and losing the original error.
