---
"ownsand-cli": patch
---

Bound the credential reads and lock waits used to adopt a rotated Logto token to the same cancellation-aware deadline as the refresh recovery wait.
