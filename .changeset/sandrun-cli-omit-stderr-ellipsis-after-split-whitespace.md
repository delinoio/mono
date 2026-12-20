---
"sandrun-cli": patch
---

Omit the truncation ellipsis from a guest failure diagnostic when the 64 KiB stderr limit only cut a multi-byte Unicode whitespace character in two.
