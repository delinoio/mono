---
"delino-gateway": patch
"@servers/gateway-api": patch
---

Apply guard rules to tool call arguments that write characters as `\u` or `\/` JSON escapes. A `mask` rule now masks such content and a `block` rule now blocks the call.
