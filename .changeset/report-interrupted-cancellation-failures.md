---
"@servers/accounts-api": patch
---

Log the failures of a subscription cancellation reconciliation run when a server shutdown interrupts it. Before, the shutdown could hide a failure that had already occurred.
