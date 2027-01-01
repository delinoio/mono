---
"ownsand-agent": patch
---

Keep paused sandboxes when the agent cannot read their saved memory state. Resume returns `unavailable` if this read fails before the runtime uses the state, so callers can retry. The agent also retries a restore that undoes an unrecorded pause if it cannot read the saved state. Hyper-V also keeps a paused sandbox when a file lock blocks removal of the saved state completion marker before guest start.
