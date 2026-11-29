---
"sandrun-cli": patch
---

Return the exec or transfer result of an ended MCP tool wait, not a plain deadline error, when the tool deadline expires before the server sees the end of the wait.
