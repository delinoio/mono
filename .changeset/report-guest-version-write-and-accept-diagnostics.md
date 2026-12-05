---
"ownsand-agent": patch
---

The OwnSand guest helper now exits with status 1 and reports the failure on standard error when `--version` cannot write its output. A terminal accept error no longer logs the unix socket path; the log names the operation and the cause. The fix requires a guest image with the updated helper.
