---
"ownsand-api": patch
---

Use UTC for database migrations even when the connection URL specifies a time zone with a mixed-case parameter name. Request connections keep their configured time zone.
