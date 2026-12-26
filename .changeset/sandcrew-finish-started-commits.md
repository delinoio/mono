---
"@servers/sandcrew-api": patch
---

Finish a database commit that already started when its caller is canceled, so that a session change keeps its log record, its metrics and its push notification.
