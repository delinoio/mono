---
"ownsand-agent": patch
---

Count the relay flush budget from the closure of the agent channel. A receive loop that is still in a synchronous step no longer delays the cancellation of an established relay connection.
