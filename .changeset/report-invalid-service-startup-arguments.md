---
"ownsand-agent": patch
---

The Windows service connects to the service control manager and reports an invalid `run` flag or `--service-manager` value as a service-specific error with exit status 2. Before, the process exited before it connected, so the start ended in a start timeout (error 1053) without a diagnostic. The diagnostic goes to `agent.log` or the Event Log and holds no argument value. Interactive `run` prints the same usage text as before.
