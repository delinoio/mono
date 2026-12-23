---
"sandrun-cli": patch
---

The MCP `exec` and `exec_output` tools now return `deadline_exceeded` when an earlier caller deadline ends before the result completes.
