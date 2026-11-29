---
"accounts-api": patch
---

Write the `billing_notification_queued` log record after the notification commits. Each new notification ID produces one record. Rolled-back inserts and duplicate keys produce none.
