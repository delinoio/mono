---
"@servers/accounts-api": patch
"@servers/ownsand-api": patch
"@servers/sandrun-api": patch
---

Bound the exporter cleanup after a failed telemetry initialization to the shutdown timeout, so a metrics collector that does not answer no longer delays the startup error.
