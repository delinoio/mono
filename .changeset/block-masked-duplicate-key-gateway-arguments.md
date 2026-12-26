---
"@servers/gateway-api": patch
"delino-gateway": patch
---

A mask rule now blocks tool call arguments that have duplicate JSON keys or more than 128 nesting levels, with status 403. Before, the gateway could release them as invalid JSON.
