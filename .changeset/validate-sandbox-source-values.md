---
"ownsand-sdk": patch
---

Reject an unspecified or unknown base image and a snapshot or template ID that is not a canonical UUID v7 in `createSandbox` before the request, as the shared Go validation does.
