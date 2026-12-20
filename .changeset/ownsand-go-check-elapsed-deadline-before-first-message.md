---
"ownsand-cli": patch
"@servers/sandrun-api": patch
---

Check an elapsed caller deadline before a peer request sends its first data channel message. The request now returns `context.DeadlineExceeded` without writing a torn frame or retiring the session.
