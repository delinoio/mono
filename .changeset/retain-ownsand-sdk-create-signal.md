---
"ownsand-sdk": patch
---

Keep the abort signal of each `createSandbox` call for its whole run, so reusing and changing one input object no longer changes the cancellation of a create in progress.
