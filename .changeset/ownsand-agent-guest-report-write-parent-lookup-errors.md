---
"ownsand-agent": patch
---

Report a guest write parent lookup failure other than a missing directory, such as an unsearchable ancestor, as a file system error instead of a missing parent. A small write also no longer fails with permission denied when the helper runs under an owner-restricting umask such as `0200` or `0400`.
