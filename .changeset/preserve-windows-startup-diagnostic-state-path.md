---
"ownsand-agent": patch
---

The Windows service writes its startup diagnostic for an invalid configuration to the exact `OWNSAND_AGENT_STATE_DIR` value that a valid configuration uses. Before, it trimmed the value, so `agent.log` could land in a different directory. A blank value still selects the default state directory.
