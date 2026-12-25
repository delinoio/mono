---
"ownsand-cli": patch
---

Fail a file read with a data path error when a chunk has a negative offset or an end offset that overflows an `int64`. The Go SDK `ReadFile` and `ReadFileFrom` no longer write the bytes of such a chunk at the wrong position or drop them as a duplicate.
