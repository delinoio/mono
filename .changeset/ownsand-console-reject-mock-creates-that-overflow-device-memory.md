---
"ownsand-console": patch
---

Make the mock `CreateSandbox` reject a create that would push the allocated memory of a device above the maximum 64-bit value, before it changes any state.
