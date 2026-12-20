---
"ownsand-cli": patch
"@servers/sandrun-api": patch
---

Read the failure error of a peer stream only after its failed signal closes. This fixes a data race and a stale nil that could trigger recovery for a stream that had already recorded an invalid frame.
