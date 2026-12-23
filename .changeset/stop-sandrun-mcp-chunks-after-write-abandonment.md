---
"sandrun-cli": patch
---

`sandrun mcp` no longer continues to send a large response after it abandons the blocked write. If the client reads again before the process exits, only the part that was already being written can still arrive.
