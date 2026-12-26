---
"@servers/sandcrew-api": patch
---

End a `WatchSession` stream with `not_found`, not `internal`, when its viewer heartbeat runs at the same time as the deletion of the session.
