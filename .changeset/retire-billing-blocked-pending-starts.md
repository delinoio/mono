---
"sandrun-api": patch
---

Retire a pending program start when OwnSand confirms that its sandbox ended during a billing block, so the request is retried instead of staying in STARTING.
