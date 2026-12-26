---
"@servers/gateway-api": patch
"delino-gateway": patch
---

Apply tool policies to the `web_search_options` field of Chat Completions requests. The gateway checks it as a tool with the name and type `web_search`, so a policy that does not allow this tool now rejects the request before the provider call.
