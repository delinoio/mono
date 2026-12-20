---
"@servers/ownsand-api": patch
---

Keep a committed delete intent of a sandbox whose create command was never sent (a send error before the queue, an expired import wait or a rejected import) for delete reconciliation, instead of overwriting it with `CREATE_FAILED`.
