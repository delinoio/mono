---
"ownsand-agent": patch
---

Refuse an agent channel envelope when the channel closes while the agent sends it, so that the agent logs the unsent message instead of treating it as queued.
