---
"delino-gateway": patch
"@servers/gateway-api": patch
---

Fall back to another route when a Realtime upstream refuses the connection or does not resolve, and record the attempt as failed instead of uncertain.
