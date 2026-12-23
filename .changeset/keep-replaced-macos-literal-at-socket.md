---
"ownsand-agent": patch
---

On macOS, closing a guest helper `unix://@name` test listener no longer removes a socket that another process put at the path while the listener started.
