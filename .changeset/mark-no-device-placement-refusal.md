---
"@delino/ownsand-protos": patch
"@servers/ownsand-api": patch
---

When no device can run a new sandbox now, `CreateSandbox` marks its `unavailable` error with the placement failure reason `NO_DEVICE_AVAILABLE`, so a caller can tell that the request created no sandbox. The code, the message and the retry behavior do not change.
