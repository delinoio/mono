---
"ownsand-agent": patch
---

Close the agent channel when a heartbeat acknowledgement is processed at or after the acknowledgement deadline, instead of letting it extend the expired channel.
