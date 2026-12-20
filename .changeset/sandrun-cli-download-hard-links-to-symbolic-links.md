---
"sandrun-cli": patch
---

Accept a download archive that holds a hard link to a symbolic link staged earlier in the same archive, as GNU tar writes it. The extractor links the symbolic link itself and still checks its target text.
