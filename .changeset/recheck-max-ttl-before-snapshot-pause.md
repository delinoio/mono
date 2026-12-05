---
"ownsand-agent": patch
---

Check the maximum TTL again after the pause record of a failed snapshot is saved. When the deadline passed during the save, the agent sends no PAUSED update and ends the sandbox with MAX_TTL_EXPIRED.
