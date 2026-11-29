---
"ownsand-agent": patch
"ownsand-cli": patch
"sandrun-cli": patch
---

Use the same file replacement code for agent state, guest write records, and CLI credentials and settings. Sync SandRun settings before replacement and retry Windows sharing errors when saving them.
