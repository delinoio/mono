---
"ownsand-agent": patch
---

Treat an `agent.json` that holds a JSON `null` as an error, like `identity.json`. `status` reports it and exits with `1`, `run` stops before it builds the control plane client, and the file is never rewritten.
