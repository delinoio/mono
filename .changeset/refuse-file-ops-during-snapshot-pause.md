---
"ownsand-agent": patch
---

Refuse file reads and writes with a state error while a failed snapshot resume leaves the sandbox VM paused, instead of waiting for the guest to time out.
