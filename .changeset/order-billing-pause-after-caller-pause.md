---
"ownsand-api": patch
---

Send no billing pause command for a sandbox that a caller already paused while the billing pass waited. Release a caller pause marker that never reached an agent, after a lost write acknowledgement or a queue rejection with a transient clean-up failure, so billing's resume is not blocked.
