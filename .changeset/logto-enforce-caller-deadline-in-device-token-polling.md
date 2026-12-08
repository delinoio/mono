---
"ownsand-cli": patch
"sandrun-cli": patch
---

Enforce the caller deadline during device token polling. A due caller deadline now returns `context.DeadlineExceeded` before another request, a late token or `ErrExpired` can win, even while the context has not published the deadline yet.
