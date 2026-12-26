---
"@servers/sandcrew-api": patch
---

Make `sandcrew-bridge` exit with code 1 for invalid arguments when its standard error reader is closed, instead of ending by `SIGPIPE`.
