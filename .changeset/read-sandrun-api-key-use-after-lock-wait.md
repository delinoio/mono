---
"@servers/sandrun-api": patch
---

Read the stored API key last-use time in a separate statement when another instance's overlapping write made the update skip, so the next write is due one minute after the stored write.
