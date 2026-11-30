---
"ownsand-api": patch
---

Preserve nanosecond precision for sandbox creation and deadlines. The API and agent receive the exact maximum deadline for new sandboxes, including when the maximum TTL is one nanosecond.
