---
"ownsand-agent": patch
---

Cancel the pending host lookups of the gateway DNS server when a macOS or Windows sandbox network closes, so teardown no longer waits for a slow or unreachable host resolver and the DNS worker goroutines exit promptly.
