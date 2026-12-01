---
"ownsand-agent": patch
---

Keep the agent state directories readable and writable by the service account on Linux and macOS when the process umask masks owner access. Repair the required directories when the agent opens an existing store.
