---
"@servers/sandrun-api": patch
---

Recheck organization membership and integration permissions before linking, updating, or unlinking a GitHub installation. If the recheck denies the request, SandRun preserves the installation and its runners.
