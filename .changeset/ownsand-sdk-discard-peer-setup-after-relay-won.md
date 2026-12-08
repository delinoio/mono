---
"ownsand-sdk": patch
---

Discard a peer setup that finishes after a relay fallback was committed. The unused session is closed, so the waiting callers and later operations no longer use different data paths.
