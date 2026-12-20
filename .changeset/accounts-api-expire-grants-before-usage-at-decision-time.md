---
"@servers/accounts-api": patch
---

Expire grants that the recorded billing decision already counts as due before a usage deduction consumes credit, so a slower clock sample no longer spends them and leaves only part of the expiry for the worker.
