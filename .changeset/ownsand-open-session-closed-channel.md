---
"@servers/ownsand-api": patch
---

`OpenSession` now always reports that the agent channel closed when the channel closes before the final decision. Before, the message could instead say that the session ended before it opened.
