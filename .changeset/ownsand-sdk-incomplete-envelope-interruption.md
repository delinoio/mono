---
"ownsand-sdk": patch
---

Relay `Exec`, `AttachExec` and `ReadFile` streams of the TypeScript SDK now recover when the response body ends inside a Connect envelope, instead of ending the operation with `invalid_argument`. A status that the server sent keeps its code.
