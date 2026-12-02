---
"ownsand-agent": patch
---

The Windows service connects to the service control manager before it prepares the state directory and opens `agent.log`. A slow or blocking state directory no longer ends the start in a start timeout (error 1053). A log setup failure is still reported to the Event Log.
