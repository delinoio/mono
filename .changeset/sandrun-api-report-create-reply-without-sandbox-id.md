---
"@servers/sandrun-api": patch
---

A successful sandbox creation reply without a sandbox ID is now logged as a missing ID, not as a runner storage failure. The runner stays pending and SandRun replays the original create request.
