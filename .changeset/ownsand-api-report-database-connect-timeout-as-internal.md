---
"@servers/ownsand-api": patch
---

Report a database connect timeout as an internal error in the log while the request is still live, instead of mapping it to a request deadline.
