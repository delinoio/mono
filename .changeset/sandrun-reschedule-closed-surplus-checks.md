---
"sandrun-api": patch
---

Reschedule GitHub surplus checks after a claim timeout closes the database connection. This lets other due checks proceed and preserves the schedule of newer checks.
