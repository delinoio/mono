---
"sandrun-cli": patch
---

Return `deadline_exceeded` from an ordinary MCP tool call whose handler completes strictly after the 50-second tool deadline, instead of accepting the late result.
