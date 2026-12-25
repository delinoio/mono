---
'ownsand-agent': patch
---

Refuse the filesystem root as the state directory on Linux and macOS, so the agent cannot restrict access to the whole host.
