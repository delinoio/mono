---
"ownsand-agent": patch
---

Resuming a memory-state-paused sandbox of the `process` test runtime after an agent restart now keeps a recorded socket directory that the sandbox does not own, and logs a warning, instead of deleting it with its contents.
