---
"@servers/sandrun-api": patch
---

Give every due GitHub surplus check an attempt when more checks stay unsettled than the lease holder remembers. Checks that fell off that memory no longer outrank a later due check that no pass has attempted.
