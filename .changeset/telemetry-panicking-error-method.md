---
"@servers/accounts-api": patch
"@servers/gateway-api": patch
"@servers/lino-api": patch
"@servers/ownsand-api": patch
"@servers/sandcrew-api": patch
"@servers/sandflow-api": patch
"@servers/sandrun-api": patch
---

Keep error-level log calls from panicking when `SENTRY_DSN` is set and the first error attribute is a value whose `Error` method panics, such as a nil pointer. The error report now uses the same text as standard output.
