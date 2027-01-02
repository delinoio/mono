---
"@servers/gateway-api": patch
---

Write the `gateway_server_failed` record before telemetry shuts down so OTLP log export and GlitchTip receive startup and serve failures.
