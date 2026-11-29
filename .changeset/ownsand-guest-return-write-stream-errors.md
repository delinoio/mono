---
"ownsand-agent": patch
---

The guest helper returns a terminal stream receive error immediately while admitted file writes finish in the background. A matching finish retry can recover the saved result on a new stream.
