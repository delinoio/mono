---
"ownsand-api": patch
---

Close an idle relay connection at the receive deadline, 90 seconds after the last complete inbound frame, and no longer up to ten seconds later at a periodic check.
