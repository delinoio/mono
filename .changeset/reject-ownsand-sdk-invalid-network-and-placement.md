---
"ownsand-sdk": patch
---

`createSandbox` now rejects an `UNSPECIFIED` or unknown network mode, a device ID that is not a UUID v7, and an `UNSPECIFIED` placement host OS or architecture with an `OwnSandValidationError`, before it calls `onCreateRequest` or sends a request.
