---
"ownsand-agent": patch
"@servers/ownsand-api": patch
"@servers/sandrun-api": patch
---

Return the context error from the shared retry backoff sleep when the context has already ended, including for zero and short delays.
