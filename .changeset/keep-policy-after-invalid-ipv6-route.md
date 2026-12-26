---
"ownsand-agent": patch
---

On Linux, `ownsand-agent` now fails a network policy refresh when an IPv6 route record is incomplete or invalid. It keeps the policy that it applied last. Before, it applied a new policy without that route.
