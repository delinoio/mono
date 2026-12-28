---
"@servers/sandcrew-api": patch
---

`ListSessionEvents` returns `next_sequence` 0 when a page of 8 MiB or more holds the last stored event.
