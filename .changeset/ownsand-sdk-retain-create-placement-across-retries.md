---
"ownsand-sdk": patch
---

Keep the sandbox placement of the `createSandbox` call across retries, so a later change to the caller's placement does not change the retried request.
