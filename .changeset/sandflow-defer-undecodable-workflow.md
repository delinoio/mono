---
"@servers/sandflow-api": patch
---

Discard unknown fields when saving a workflow and defer an undecodable stored workflow definition by one minute, so one bad definition does not stop other scheduled starts.
