---
"ownsand-agent": patch
---

The Windows guest helper now ends every process that a timed-out command started, including processes whose parent already exited, never signals a process that only reuses a process ID, and logs a warning when the cleanup is unresolved. A command with a timeout can no longer start a process with `CREATE_BREAKAWAY_FROM_JOB`.
