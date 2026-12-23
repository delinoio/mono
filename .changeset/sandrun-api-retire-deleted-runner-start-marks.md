---
"@servers/sandrun-api": patch
---

A deleted runner no longer blocks a rollback to an image without start reservations: completed deletion clears its program start marks, and the rollback check ignores the marks of ended runners without pending sandbox cleanup.
