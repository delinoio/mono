---
"@servers/accounts-api": patch
---

Exit with status 0 when a shutdown signal cancels the startup migration connection while its TCP dial is in flight, instead of exiting with status 1 and the error "operation was canceled".
