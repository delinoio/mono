---
"sandrun-api": patch
---

Hold queued GitHub job requests back from runner provisioning while the GitHub App is not configured. They still expire at their maximum queue wait.
