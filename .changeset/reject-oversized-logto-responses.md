---
"ownsand-cli": patch
"sandrun-cli": patch
---

Reject Logto response bodies larger than 1 MiB before decoding them. For oversized OAuth error replies, report the HTTP status.
