---
"ownsand-sdk": patch
---

Reject with the abort reason of the caller, and not with `OwnSandHandleClosedError`, when an `exec` handle that nobody has read cached the closure of the sandbox handle and the caller then aborts before the first `next()` or `wait()`.
