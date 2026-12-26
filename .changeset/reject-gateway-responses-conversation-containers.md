---
"@servers/gateway-api": patch
"delino-gateway": patch
---

A Responses request that names a provider conversation or container is now refused, including a `code_interpreter` tool with a container ID. A container with `type: auto` still works.
