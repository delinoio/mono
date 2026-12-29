---
"@servers/sandflow-api": patch
"@delino/sandflow-protos": patch
"@apps/delino-docs": patch
---

Skip scheduled starts while a SandFlow workflow has an unfinished run. Existing paused or waiting runs block their workflow's schedule until they finish or are cancelled. The API reports the time and count of skipped starts, and the trigger guide explains the behavior.
