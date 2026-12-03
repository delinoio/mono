---
"ownsand-api": patch
---

Reserve a freed outbound queue slot once more when the queue-full wait ends, so a send no longer closes the agent channel when the writer made room at the deadline.
