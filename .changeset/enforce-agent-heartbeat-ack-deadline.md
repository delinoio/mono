---
"ownsand-agent": patch
---

Close the agent channel at the heartbeat acknowledgement deadline with a watchdog timer instead of at the first heartbeat tick after it.
