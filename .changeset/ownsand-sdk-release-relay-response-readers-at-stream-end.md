---
"ownsand-sdk": patch
---

A relay response body that wraps the body of a custom `fetch` now releases its lock on the original response body when the source ends or fails, and not only after an abort or a cancel. The original body is unlocked after its last byte, and a failed source read still reports the original error.
