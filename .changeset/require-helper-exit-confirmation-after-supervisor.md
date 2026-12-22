---
"ownsand-agent": patch
---

Keep a process-runtime sandbox, its files and its exit notification until the guest helper exit is confirmed, so a supervisor that ended without proof, such as one that was killed on macOS, no longer lets cleanup remove the files of a helper that may still run.
