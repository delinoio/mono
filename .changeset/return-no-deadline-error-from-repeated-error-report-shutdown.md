---
"@servers/accounts-api": patch
"@servers/gateway-api": patch
"@servers/ownsand-api": patch
"@servers/sandrun-api": patch
---

Return no deadline error when server telemetry shuts down again after the error
reports were sent. A repeated or overlapping shutdown with time left no longer
writes a `telemetry_shutdown_failed` record with the `deadline_exceeded` class
for them.
