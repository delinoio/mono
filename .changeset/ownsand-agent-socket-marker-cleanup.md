---
"ownsand-agent": patch
---

Keep the socket directory owner marker until the rest of the directory is removed, so a failed cleanup stays retryable.
