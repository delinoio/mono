---
"delino-gateway": patch
"@servers/gateway-api": patch
---

Give health probes separate deadlines for resolving credentials and contacting providers so slow credential lookups no longer count toward provider outages.
