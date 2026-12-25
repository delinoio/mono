---
"ownsand-agent": patch
---

Restore owner-only permissions (mode `0600`) on an existing console log when the agent opens it, so a Firecracker log that an older version created with wider permissions is no longer readable by other local users.
