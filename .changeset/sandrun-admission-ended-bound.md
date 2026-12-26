---
"@servers/sandrun-api": patch
---

Stop the reconciliation of a vendor admission at once when the watch stream that started it has already ended. Before, a database probe or a vendor release could still run.
