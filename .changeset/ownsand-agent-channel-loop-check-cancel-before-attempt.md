---
"ownsand-agent": patch
---

Stop the agent channel loop before it starts a reconnect attempt when shutdown or device removal is already observable, so shutdown no longer waits for one more state read.
