---
"ownsand-agent": patch
"sandcrew-bridge": patch
---

Extract a tar file entry that sits directly under an in-root directory link by creating the missing link target with mode 0700, so the archive no longer fails on that entry. A later header for the target directory still sets its mode.
