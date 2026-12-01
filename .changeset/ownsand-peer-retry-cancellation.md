---
"ownsand-cli": patch
---

Return the caller's cancellation or deadline error when its context ends as a peer exec or file read reaches the session retry limit. A file read still reports the bytes it delivered.
