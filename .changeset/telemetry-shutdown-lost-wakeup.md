---
"@servers/accounts-api": patch
"@servers/gateway-api": patch
"@servers/lino-api": patch
"@servers/ownsand-api": patch
"@servers/sandcrew-api": patch
"@servers/sandflow-api": patch
"@servers/sandrun-api": patch
---

Update the Sentry SDK to v0.50.1, which fixes a shutdown that could wait until its deadline and report an error although the queued error reports were already sent.
