---
"ownsand-agent": patch
---

On Windows hosts, send a guest link frame again when the Hyper-V socket buffer is full, for at most 10 seconds, instead of closing the tunnel connection at once.
