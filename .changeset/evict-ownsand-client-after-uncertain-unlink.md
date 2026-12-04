---
"sandrun-api": patch
---

Evict the cached OwnSand client after an unlink or organization deletion whose final COMMIT reply was lost, while a rollback or a newer link keeps its client.
