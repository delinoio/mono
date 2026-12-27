---
"ownsand-sdk": patch
---

Errors of the TypeScript SDK no longer carry the API key or access token in `ConnectError.metadata` when a server or proxy echoes it in a response header or trailer.
