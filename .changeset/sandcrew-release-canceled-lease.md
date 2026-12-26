---
"@servers/sandcrew-api": patch
---

Release a lease that was acquired while the instance stopped, so that the next instance does not wait for it to expire before it runs the background work.
