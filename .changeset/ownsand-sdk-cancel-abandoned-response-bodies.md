---
"ownsand-sdk": patch
---

Cancel the pending response body of an abandoned `CreateSandbox` attempt or relay stream once, and release its original body lock without waiting for `cancel()`.
