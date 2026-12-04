---
"ownsand-agent": patch
---

Keep `status.json` present and renewed while the device removal retries its confirmation, also after a restart that continues an interrupted removal, so `ownsand-agent status` shows the removal in progress instead of reporting that the agent has not run.
