---
"@servers/sandcrew-api": patch
---

Keep the collector of a running session when the database fails to record an attach. The collector now waits and attaches again instead of restarting at once and replaying the guest event log.
