---
"ownsand-sdk": patch
---

The in-memory control plane that the TypeScript SDK tests use now answers HTTP 405 with `Allow: POST` to a request with any method other than POST for a known RPC, before it reads the body or invokes a fixture handler, like the Connect handler of the real server. A test can no longer pass because the fake served a GET request that the real server rejects.
