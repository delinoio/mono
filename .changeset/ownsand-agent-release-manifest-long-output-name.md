---
"ownsand-agent": patch
---

Write `release-manifest` output atomically to a destination with a long valid basename. The temporary file now has a short fixed name, so a 255-byte destination basename no longer fails with `file name too long`.
