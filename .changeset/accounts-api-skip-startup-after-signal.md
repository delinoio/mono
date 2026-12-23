---
"@servers/accounts-api": patch
---

Skip the billing worker, metrics and the public server when a shutdown signal arrives between the last startup check and the start of the background tasks. The server now exits without a drain.
