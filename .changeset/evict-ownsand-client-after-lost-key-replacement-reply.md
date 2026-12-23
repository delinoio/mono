---
"@servers/sandrun-api": patch
---

Evict the cached OwnSand client when the reply to the `COMMIT` of an API key replacement is lost, so the instance does not keep a client of the previous key.
