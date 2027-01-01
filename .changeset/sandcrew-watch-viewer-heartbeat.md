---
"@servers/sandcrew-api": patch
---

Keep the `WatchSession` viewer heartbeat running while the stream catches up on a transcript, stop the heartbeat before removing the viewer row, and log a failed removal with the session ID and stream ID.
