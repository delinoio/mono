---
"ownsand-agent": patch
---

Retry a failed caller delete on the next tick when a failed sandbox creation left a cleanup marker and no VM handle. The agent keeps the caller's deletion reason even if a TTL deadline passes.
