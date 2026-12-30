---
"ownsand-agent": minor
---

Released agents reject the unisolated `process` runtime. Unset `OWNSAND_AGENT_RUNTIME=process` to use the host's VM runtime. For local end-to-end tests that require the process runtime, build the agent from source with the default development version.
