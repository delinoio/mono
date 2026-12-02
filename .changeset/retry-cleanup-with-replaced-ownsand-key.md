---
"sandrun-api": patch
---

Keep sandbox cleanup pending when OwnSand rejects an OwnSand key that an admin replaced during the call, so the next attempt deletes the sandbox with the replacement key. A rejection of the current key still ends cleanup through the sandbox idle TTL.
