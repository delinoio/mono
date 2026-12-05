---
"ownsand-api": patch
---

Return `canceled` or `deadline_exceeded`, the status that the relay gate logs, when a relay RPC handler finds its call already released because the caller context ended, instead of `internal`.
