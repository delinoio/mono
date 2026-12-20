---
"@servers/accounts-api": patch
---

Stop startup with exit status 0 when a shutdown signal arrives while the server resolves the `ADDR` or `METRICS_ADDR` host name, instead of waiting for the resolver.
