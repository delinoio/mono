---
"ownsand-sdk": patch
---

Reject `Sandbox.pause()`, `resume()`, `delete()` and `snapshot()` with the caller's abort reason when the signal aborts before the SDK uses a successful reply, instead of returning the late result. A canceled call keeps the cached sandbox record. An acknowledged delete still closes the handle.
