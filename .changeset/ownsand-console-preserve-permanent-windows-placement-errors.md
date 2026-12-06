---
"ownsand-console": patch
---

Make the mock `CreateSandbox` return `FAILED_PRECONDITION` for a Windows guest with outbound or omitted networking when the only compatible device is offline, instead of the retryable `UNAVAILABLE` error.
