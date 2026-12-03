---
"ownsand-api": patch
---

Keep a live agent relay connection registered when a replacement connection arrives with an already canceled request context. The canceled replacement is rejected and no longer evicts the connection that can still serve.
