---
"@servers/sandrun-api": patch
---

Start no background task after a shutdown starts. Before, a shutdown at the moment the service acquired its lease could still start request dispatch and daily jobs.
