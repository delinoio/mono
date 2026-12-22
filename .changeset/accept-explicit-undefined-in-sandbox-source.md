---
"ownsand-sdk": patch
---

Accept an explicitly `undefined` inactive selector in `SandboxSourceInput` under `exactOptionalPropertyTypes`. A source that defines two selectors still fails to compile and fails validation at runtime.
