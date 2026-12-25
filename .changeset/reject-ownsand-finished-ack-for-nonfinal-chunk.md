---
"ownsand-cli": patch
---

Fail a file write with a data path error when the agent acknowledges a chunk without `finish` as finished. The Go SDK `WriteFile` and `FileWrite.WriteChunk` no longer return success for such an acknowledgement, and `FileWrite` keeps the path and the salt for a retry after a rejected first acknowledgement.
