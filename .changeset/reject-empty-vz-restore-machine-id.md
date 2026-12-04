---
"ownsand-agent": patch
---

Reject an empty machine identifier in a snapshot before the Virtualization.framework restore, so a memory-state restore fails with an ordinary error and the create falls back to a cold boot of the snapshot disk.
