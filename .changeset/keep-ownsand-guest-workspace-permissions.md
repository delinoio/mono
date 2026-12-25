---
"ownsand-agent": patch
---

Create the private write workspace in the destination directory of a write to another volume, and set its mode, through a pinned descriptor. A concurrent change of the workspace path can no longer make the helper change the permissions of an unrelated file or directory, and the helper rejects a workspace that it cannot verify.
