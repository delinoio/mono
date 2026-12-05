---
"ownsand-agent": patch
---

Keep the error of the last failed readiness probe when the guest readiness wait rejects a late successful reply because the caller context ended, so the returned error shows both the context error and the probe failure.
