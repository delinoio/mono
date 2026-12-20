---
"ownsand-sdk": patch
---

Discard a `GetSandbox` reply that arrives after the caller aborted. `Sandbox.get()` and `waitUntilStable()` now reject with the abort reason and leave `sandbox.info` unchanged.
