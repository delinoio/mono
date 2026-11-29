---
"ownsand-cli": patch
---

On Linux and macOS, the first Ctrl-C now cancels `ownsand member accept --secret-file` while it waits for a FIFO writer or reads from a stalled writer. The CLI exits with status 130 before sending an invitation acceptance request.
