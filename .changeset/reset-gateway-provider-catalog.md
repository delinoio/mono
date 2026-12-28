---
"delino-gateway": patch
"@servers/gateway-api": patch
---

Reset synchronized model facts and sync status when a provider is removed or changes its base URL. Retain manually entered model values and discard in-flight sync results from the previous configuration.
