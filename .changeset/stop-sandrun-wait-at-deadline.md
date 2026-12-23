---
"sandrun-cli": patch
---

`wait_session` and the other session waits no longer send a new status lookup after the wait deadline has passed, and they end by that deadline.
