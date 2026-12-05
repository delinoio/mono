---
"ownsand-agent": patch
---

Retry a failed startup runtime cleanup of a saved live sandbox record at the next tick, before any TTL deadline, and publish the terminal state with its reason once cleanup and the terminal save succeed.
