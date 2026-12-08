---
"ownsand-agent": patch
---

Give a new Unix upload written by the guest helper the group that an ordinary new file gets in the destination directory (the directory group under a setgid parent on Linux, and always the directory group on macOS) instead of the private workspace group. An account that may not use the group keeps the workspace group.
