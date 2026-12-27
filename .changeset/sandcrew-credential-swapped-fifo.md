---
"@servers/sandcrew-api": patch
---

Keep `sandcrew-bridge` from blocking when the Codex `auth.json` is replaced with a named pipe while the credential watcher opens it.
