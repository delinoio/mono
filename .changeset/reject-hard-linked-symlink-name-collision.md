---
"sandrun-cli": patch
---

Reject directory downloads in which a later entry resolves to the same local name as a hard link to a symbolic link, instead of silently replacing that link.
