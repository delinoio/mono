---
"ownsand-agent": patch
---

Restore owner-only access to the state subdirectories that a local data wipe recreates, so a restrictive process umask no longer leaves them unreadable.
