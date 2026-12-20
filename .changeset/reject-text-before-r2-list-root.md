---
"@servers/ownsand-api": patch
---

Fail an R2 object listing page that has non-whitespace text before the `ListBucketResult` root, so export verification and clean-up retry instead of trusting a malformed page.
