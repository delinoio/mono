---
"@servers/sandrun-api": patch
"@servers/sandcrew-api": patch
---

Bind the public HTTP listeners to IPv4 on Fly so traffic on the private IPv6 network cannot bypass Fly Proxy.
