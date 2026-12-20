---
"sandrun-cli": patch
---

Reject download archive entries whose spellings, such as `dir//file` and `dir/./file`, reach one staged file, instead of silently replacing the earlier staged file.
