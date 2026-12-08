---
"sandrun-cli": patch
---

Treat a local sync manifest that is not valid UTF-8 as unreadable, so invalid bytes can no longer turn two different paths into one.
