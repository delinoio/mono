---
"@servers/sandflow-api": patch
"@delino/sandflow-protos": patch
"@apps/delino-docs": patch
---

Skip scheduled SandFlow starts while an earlier run of the same workflow is unfinished. Existing paused or waiting runs block their workflow's schedule until they finish or are cancelled. Workflow responses include the last skip time and total skip count. The SandFlow guide explains how skips affect scheduled, manual, and event starts.
