---
"ownsand-cli": patch
---

Fail `file read` with `short write` when standard output accepts fewer bytes than given without an error. The Go SDK `ReadFile` now returns `io.ErrShortWrite` in that case and counts only the bytes that the writer accepted.
