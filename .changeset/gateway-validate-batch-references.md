---
"delino-gateway": patch
"@servers/gateway-api": patch
---

Check every batch request body for provider references during upload. Refuse files that contain these references and report the input line number.
