---
"@apps/delino-docs": patch
---

Update the Delino Gateway guides for the recovery of unhealthy models: since version 0.7.2, the Gateway tries such a model again after a cooldown, also without health probes. The guides also list the related `rate_limit` answer, and that a failed connection to a provider returns `upstream_failure`.
