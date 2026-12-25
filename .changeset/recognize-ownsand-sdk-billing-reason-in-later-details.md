---
"ownsand-sdk": patch
---

Read the first billing reason other than `UNSPECIFIED` among the error details of a `resource_exhausted` error, so a detail without a reason no longer hides a later one and the error is terminal instead of retried.
