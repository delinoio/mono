---
"ownsand-agent": patch
---

On macOS, a snapshot capture now fails when the agent cannot read the size of a required snapshot file. Before, it could publish a `READY` snapshot with an understated size or a missing file.
