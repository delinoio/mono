---
"@servers/sandrun-api": patch
---

Cancel a pending public or metrics listener bind when a stop signal arrives, so SandRun exits promptly instead of waiting for hostname resolution, and keep reporting listener failures that are not the cancellation.
