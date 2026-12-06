---
"ownsand-agent": patch
---

Fail a snapshot export before any upload when the snapshot tree holds a symbolic link that the importer rejects, such as an absolute link, and name only the archive entry in the error.
