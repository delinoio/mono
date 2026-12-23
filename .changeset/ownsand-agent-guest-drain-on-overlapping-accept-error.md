---
"ownsand-agent": patch
---

The guest helper now keeps the 5-second shutdown grace for open requests when a shutdown signal overlaps a terminal accept error. It still reports the accept error.
