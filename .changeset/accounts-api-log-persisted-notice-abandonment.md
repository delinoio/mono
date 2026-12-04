---
"accounts-api": patch
---

Write the `billing_notification_failed` record after the worker settles a failed notice delivery, so the record never reports an abandonment that the database did not store.
