---
"@servers/accounts-api": patch
"@servers/ownsand-api": patch
"@servers/sandrun-api": patch
---

Let each concurrent telemetry shutdown call return at its own deadline instead of waiting for the export of another call.
