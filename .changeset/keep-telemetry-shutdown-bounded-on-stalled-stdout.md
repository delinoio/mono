---
"@servers/accounts-api": patch
"@servers/gateway-api": patch
"@servers/ownsand-api": patch
"@servers/sandrun-api": patch
---

Keep server telemetry shutdown bounded when standard output stops taking data. A failed shutdown now waits for its `telemetry_shutdown_failed` record only until the shutdown deadline, plus at most 100 milliseconds, instead of waiting for as long as the write is blocked.
