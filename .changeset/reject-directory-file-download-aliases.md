---
"sandrun-cli": patch
---

Reject directory downloads when an archive directory and a regular file, symbolic link or hard link with a different archive name, such as `Logs` and `logs`, resolve to the same local entry, in either entry order. The error reports both archive names and preserves the destination.
