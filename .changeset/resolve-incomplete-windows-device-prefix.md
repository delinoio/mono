---
"@servers/sandrun-api": patch
---

Resolve a Windows path that starts with `\??\` and has no rooted drive against the dev session workspace for file reads, file writes and command working directories.
