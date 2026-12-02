---
"sandrun-cli": patch
---

Resolve drive-relative Windows transfer paths such as `C:checkout` under the working directory when they name its drive, and against that drive's current directory otherwise.
