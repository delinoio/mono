---
"ownsand-cli": patch
---

The Go SDK no longer accepts a file write acknowledgement that it handles at or after the caller's deadline. `WriteFile`, `WriteChunk` and `Finish` return `context.DeadlineExceeded` and do not count the chunk as written, even when the context has not yet reported the deadline.
