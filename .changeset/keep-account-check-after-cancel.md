---
"delino-gateway": patch
---

A `cancel_account_connection` call of the MCP server now has no effect from the moment the person submits the page. Before, a cancel while the key was saved ended the status check, so the account could be reported as `unverified` with a retry step. The session now reports `checking` during the save.
