---
"@servers/sandrun-api": patch
---

Include `duration_ms` in the `dev_session_read_failed` and `dev_session_write_failed` warning records so failed dev session file transfers log their duration as the logging contract requires.
