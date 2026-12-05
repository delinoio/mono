---
"ownsand-agent": patch
---

Reject an enrollment reply that has no organization ID. The agent now keeps the pending key and reports a missing organization ID, like it does for a missing device ID, so a retry can finish enrollment.
