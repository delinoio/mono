---
"@delino/ownsand-protos": minor
"@servers/ownsand-api": minor
"ownsand-agent": minor
---

Pause a sandbox to the device disk. On a device that offers it, `PauseSandbox` saves the memory of the sandbox and stops its VM. The paused sandbox then uses no vCPU and no memory of the device, does not block an agent update, and is still `PAUSED` after the agent restarts. Its disk allocation includes the saved memory. `ResumeSandbox` reserves the vCPUs and memory again and fails with `unavailable` when the device has no room; the sandbox then stays paused. A saved state that cannot be restored ends the sandbox with the new end reason `RESTORE_FAILED`. The billing suspension uses the same pause. The agent offers the pause with `OWNSAND_AGENT_MEMORY_STATE_PAUSE=true`; it is off by default.
