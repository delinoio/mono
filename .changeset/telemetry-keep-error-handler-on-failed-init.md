---
"@servers/accounts-api": patch
"@servers/ownsand-api": patch
"@servers/sandrun-api": patch
---

Keep the global OpenTelemetry error handler as it was when telemetry initialization fails, so later SDK errors no longer go to the writer of the failed attempt.
