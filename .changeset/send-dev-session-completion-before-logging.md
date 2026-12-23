---
"@servers/sandrun-api": patch
---

Send the final exec event and the file read end message before logging the completion, so a stalled log write no longer loses a known result when the stream rotates and OwnSand stops retaining it.
