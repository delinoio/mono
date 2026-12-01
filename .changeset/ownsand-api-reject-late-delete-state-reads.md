---
"ownsand-api": patch
---

Return `deadline_exceeded` when a sandbox state read finishes at or after the delete wait deadline. The delete stays committed and can still finish.
