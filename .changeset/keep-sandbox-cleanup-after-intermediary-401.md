---
"sandrun-api": patch
---

Keep sandbox cleanup pending and the OwnSand key valid when an intermediary answers with a plain HTTP 401; only an OwnSand wire rejection ends cleanup through the sandbox idle TTL.
