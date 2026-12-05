---
"ownsand-agent": patch
---

Return `ABORTED` for a snapshot create that a delete canceled when it meets the cleanup entry of an unpublished create, and keep the entry for a later removal.
