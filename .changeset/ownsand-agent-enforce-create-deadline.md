---
"ownsand-agent": patch
---

End a sandbox with `MAX_TTL_EXPIRED` if its maximum deadline passes before startup completes. Skip VM creation if the deadline has already passed.
