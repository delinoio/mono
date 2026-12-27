---
"@servers/sandcrew-api": patch
---

A shutdown after a lease acquisition that returned an error now releases the lease of the instance, so the next instance does not wait for it to expire.
