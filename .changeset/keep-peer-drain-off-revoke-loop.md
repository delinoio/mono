---
"ownsand-agent": patch
---

Keep the bounded peer drain wait of a revoked session off the control receive loop so heartbeat acknowledgements and other commands keep flowing.
