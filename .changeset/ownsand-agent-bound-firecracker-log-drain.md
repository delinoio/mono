---
"ownsand-agent": patch
---

Publish the exit of a Firecracker process after a bounded wait for its console output, so a stalled console log write no longer keeps the exit open and makes every stop of the sandbox time out.
