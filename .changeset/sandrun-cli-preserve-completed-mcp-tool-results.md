---
"sandrun-cli": patch
---

Return the completed result of an MCP tool call, such as the session ID of `create_session`, when the tool deadline expires, whichever select branch runs first. A result that completes at or after an earlier caller deadline, or after caller cancellation, still returns the caller's error, and a pending call returns at the deadline.
