---
"ownsand-agent": patch
---

Reject a symbolic link at the state root in `reset` on Linux and macOS before the command takes the enrollment lock or deletes content, so that reset no longer wipes the link target. The startup check already rejected such a root.
