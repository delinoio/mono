---
"sandrun-sdk": patch
---

Observe the opening rejection of a raw server stream before its first read, so an abandoned stream raises no unhandled rejection. A later read still rejects with the original error.
