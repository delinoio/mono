---
"ownsand-agent": patch
---

Release packet references after the userspace network stack handles new UDP flows. This avoids retaining packets after the agent accepts or drops the first datagram.
