---
"ownsand-sdk": patch
---

`createSandbox` now waits for an asynchronous `onCreateRequest` callback before it sends the first request. A rejection of the callback, or a caller abort during the wait, fails the create before any request and leaves no unhandled rejection.
