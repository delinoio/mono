---
"ownsand-agent": patch
---

Continue startup when the agent cannot remove an abandoned snapshot transfer archive. The agent logs a warning and loads the readable published snapshots; the next start retries the removal.
