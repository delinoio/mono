---
"ownsand-agent": patch
---

Reject an Enroll reply that arrives after the caller cancelled or the enrollment deadline ended. The command now persists no device ID or API origin, keeps the pending key and reports the cancellation or the timeout. A retry enrolls with the same key.
