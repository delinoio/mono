---
"@servers/sandrun-api": patch
---

Prevent a failed runner start from deadlocking with runner profile deletion. The settlement of a failed exec or a rejected cold sandbox creation now locks the runner profile before the runner and request, in the order that profile deletion uses.
