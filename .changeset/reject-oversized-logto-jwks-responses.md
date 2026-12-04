---
"accounts-api": patch
"ownsand-api": patch
"sandrun-api": patch
---

Reject Logto JWKS responses larger than 1 MiB instead of truncating them, so an oversized response keeps the cached keys and starts the refresh cooldown.
