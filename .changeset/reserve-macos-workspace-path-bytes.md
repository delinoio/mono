---
"@servers/sandrun-api": patch
"@apps/sandrun": patch
---

Cap the workspace path of a macOS dev session profile at 959 UTF-8 bytes on create and update, so the sync files next to the workspace fit the 1,024-byte pathname limit of the macOS guest. The console form and mock report the same limit. Linux and Windows keep 1,024 bytes, and an administrator can replace a saved over-limit macOS path in one update.
