---
"@servers/sandrun-api": patch
---

`SANDRUN_SECRET_KEYS` no longer accepts a key with a line break inside it. A deployed value that has such a line break now stops the server at startup, so remove the line break before you upgrade.
