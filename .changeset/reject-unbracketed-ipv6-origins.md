---
"@servers/accounts-api": patch
"@servers/gateway-api": patch
"@servers/ownsand-api": patch
"@servers/sandrun-api": patch
---

Reject a configured browser origin that has an IPv6 address without brackets (for example `https://2001:db8::1:8443`), even with `GODEBUG=urlstrictcolons=0`, instead of reading the last group as a port. Write the address in brackets.
