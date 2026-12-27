---
"@servers/sandcrew-api": patch
---

Deliver the changes that commit while the event listener reconnects. An open `WatchSession` stream reads again once the listener is back, and ends with `not_found` for a session that was deleted in between.
