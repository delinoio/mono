---
"@servers/gateway-api": patch
"delino-gateway": patch
---

A policy with content rules now refuses audio output with status 403, because the gateway cannot examine audio. To keep audio output, use a policy without content rules.
