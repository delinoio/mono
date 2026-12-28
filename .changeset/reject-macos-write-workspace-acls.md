---
"ownsand-agent": patch
---

On macOS, `ownsand-guest` reports `permission_denied` when a write workspace has an ACL. Recovery retires affected records without removing entries from the rejected workspace and retries when ACL inspection itself fails.
