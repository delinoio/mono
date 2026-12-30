---
"ownsand-agent": patch
---

On macOS and Windows, recheck host addresses and directly connected networks before opening a sandbox connection. If the network policy refresh fails, close forwarded connections and block new ones until the next successful refresh.
