---
"accounts-api": patch
"ownsand-api": patch
"sandrun-api": patch
---

Reject an empty bracketed host such as `[]:80` in `ADDR`, `STUN_ADDR` and `METRICS_ADDR` at startup, because it silently bound all interfaces like `:80`.
