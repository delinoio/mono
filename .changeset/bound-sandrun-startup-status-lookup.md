---
"sandrun-api": patch
---

Cancel a pending OwnSand status lookup at the runner startup deadline so SandRun can fail the runner, clean up the sandbox and retry the request.
