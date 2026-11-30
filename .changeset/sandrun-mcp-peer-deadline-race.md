---
"sandrun-cli": patch
---

Return the exec outcome of an ended MCP tool wait, not the server's plain `deadline_exceeded` error, when the server ends the stream with its copy of the tool deadline just before the local deadline timer runs.
