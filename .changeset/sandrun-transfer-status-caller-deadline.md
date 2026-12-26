---
"sandrun-cli": patch
---

The `transfer_status` MCP tool now returns `deadline_exceeded` when its result is ready at or after the deadline of the caller. Before, it could return the result of a finished sync or download after that deadline. A later call still returns the stored result.
