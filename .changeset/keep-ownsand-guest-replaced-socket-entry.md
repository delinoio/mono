---
"ownsand-agent": patch
---

The guest helper `unix://` test listener no longer deletes an entry that replaces its stale socket file while it cleans up. It keeps that entry and fails to start with the in-use error.
