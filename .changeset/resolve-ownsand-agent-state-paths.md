---
"ownsand-agent": patch
---

Use the same state directory for startup and status on Linux and macOS when the configured path passes through a symbolic link before a parent traversal (`..`).
