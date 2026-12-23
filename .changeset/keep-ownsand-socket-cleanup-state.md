---
"ownsand-agent": patch
---

Keep the cleanup state of a macOS process-runtime sandbox when the agent cannot record its socket directory and also cannot remove it. The create now reports both errors, and a later delete removes the directory.
