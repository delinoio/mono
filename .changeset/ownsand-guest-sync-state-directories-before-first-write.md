---
"ownsand-agent": patch
---

`ownsand-guest` now flushes the state directory chain and the parent entries of `writes/` and `write-publications/` to stable storage on every start, before it admits the first write. A directory sync error fails the start, and a restart on the existing directories repeats the sync.
