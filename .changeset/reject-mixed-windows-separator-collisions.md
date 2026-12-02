---
"sandrun-cli": patch
---

Reject directory downloads on Windows when a regular file and a symbolic link have different archive names, such as `x\y` and `x/y`, that resolve to the same local entry. The error reports both archive names and preserves the destination.
