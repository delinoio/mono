# @delino/sandflow-protos

## 0.0.3

### Patch Changes

- e05e293: Skip scheduled SandFlow starts while an earlier run of the same workflow is unfinished. Existing paused or waiting runs block their workflow's schedule until they finish or are cancelled. Workflow responses include the last skip time and total skip count. The SandFlow guide explains how skips affect scheduled, manual, and event starts.

## 0.0.2

### Patch Changes

- ef82335: Use a lowercase UUID v7 for each SandFlow delivery. Update custom clients that send random UUIDs. Select the organization in Console to list its Linux profiles. Console shows the complete JSON for results that do not match the command or agent format.

  Finish active runs before you update the worker. The worker now sends manager evidence as an array and limits each result to 16 KiB. A command or agent attempt fails if the executor returns no result. The archive meter counts only verified archives with a stored organization ID.

## 0.0.1

### Patch Changes

- d20cdd7: Author and monitor durable TypeScript and goal workflows, recover failed steps and manage workflow memory.
