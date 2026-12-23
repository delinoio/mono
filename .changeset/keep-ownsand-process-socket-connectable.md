---
"ownsand-agent": patch
---

Keep the guest helper socket of the macOS `process` test runtime connectable when the agent runs under a umask that removes owner write access, so a snapshot restore no longer stalls at guest readiness.
