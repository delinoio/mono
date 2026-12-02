---
"ownsand-agent": patch
---

Bound the macOS process runtime's wait for the guest supervisor's first reply. A canceled create or a stuck supervisor now returns an error promptly, and a background cleanup stops the supervisor and its helper.
