---
"ownsand-agent": patch
"ownsand-api": patch
"sandrun-api": patch
"sandcrew-bridge": patch
---

Return the context error from the shared retry backoff sleep when the context has already ended, including for zero and short delays.
