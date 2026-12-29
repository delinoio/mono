---
"@servers/sandrun-api": patch
---

Recheck organization membership and integration permissions before linking, updating, or unlinking a GitHub installation. In shared mode, check the current Accounts product grant before the write. If a recheck denies the request, SandRun preserves the installation and its runners.
