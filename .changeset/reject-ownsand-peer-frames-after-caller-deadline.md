---
"ownsand-cli": patch
---

The Go SDK no longer delivers a peer-to-peer frame that it handles at or after the caller's deadline. A peer receive returns `context.DeadlineExceeded` and no frame, even when the context has not yet reported the deadline, so no exec callback, file bytes or terminal result comes from that frame.
