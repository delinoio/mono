---
"sandrun-cli": patch
---

Include client setup in the MCP `wait_session` deadline. If setup outlasts the deadline, return a deadline error without sending a session lookup.
