---
"ownsand-agent": patch
---

Cancel a stalled relay connection when its outbound queue cannot accept a new stream's initial window. The agent releases the connection's streams and reconnects while a live grant remains.
