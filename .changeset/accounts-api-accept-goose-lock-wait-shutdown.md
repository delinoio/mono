---
"@servers/accounts-api": patch
---

Exit cleanly when a shutdown signal ends the startup migration lock wait that goose 3.30.2 reports together with its last lock error.
