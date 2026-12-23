---
"sandrun-cli": patch
---

An MCP tool of `sandrun mcp` now returns `deadline_exceeded`, not `unauthenticated`, when the deadline ends during credential setup before the call's context reports it.
