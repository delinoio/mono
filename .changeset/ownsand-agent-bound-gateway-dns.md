---
"ownsand-agent": patch
---

Bound the gateway DNS work of each sandbox in the userspace network stack on macOS and Windows: limit the UDP queries in flight and the TCP connections, end a TCP connection 30 seconds after its admission, and end each host resolver lookup after 5 seconds.
