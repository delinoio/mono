---
"@servers/accounts-api": patch
"@servers/gateway-api": patch
"@servers/ownsand-api": patch
"@servers/sandrun-api": patch
---

Group HTTP server error reports from scoped IPv6 clients (for example `[fe80::1%eth0]:51234`) into one issue by replacing the address and port with `<addr>` in the grouping key.
