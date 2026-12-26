---
"sandrun-cli": patch
---

The `sync` and `download` MCP tools now return `canceled` or `deadline_exceeded` when the caller cancels or its deadline passes after a transfer starts. Before, they could return a successful transfer result. The transfer continues and stays queryable.
