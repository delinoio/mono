---
"ownsand-agent": patch
---

Preserve the failed-create reason when the agent restarts with a saved cleanup marker. Retry cleanup on subsequent ticks if startup cleanup fails.
