---
"delino-gateway": patch
"@servers/gateway-api": patch
---

Check streamed chat tool calls independently when providers omit call indexes. Reject conflicting call IDs on the same index when a tool policy is active.
