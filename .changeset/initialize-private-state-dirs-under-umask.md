---
"ownsand-agent": patch
---

Start the guest helper under a restrictive umask such as `0200`. The helper now creates its missing state, read snapshot and write record directories with mode `0700` on Unix regardless of the process umask, so it can create its lock file and snapshot directories. Existing directories keep their mode.
