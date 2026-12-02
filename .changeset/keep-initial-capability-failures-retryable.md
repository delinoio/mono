---
"ownsand-api": patch
---

Keep placement retryable when the first capability report of a device failed to persist. A state report no longer creates a partial capability record, and the scheduler treats a record without guest OSes as not reported.
