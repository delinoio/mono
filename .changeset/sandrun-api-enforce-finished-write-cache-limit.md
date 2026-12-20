---
"@servers/sandrun-api": patch
---

Keep the finished-write cache at its 4096-record limit immediately after each insertion instead of holding one extra record until the next lookup.
