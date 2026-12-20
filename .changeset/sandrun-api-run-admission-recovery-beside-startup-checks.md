---
"@servers/sandrun-api": patch
---

Run the claim poller's admission recovery in its own tracked round, with at most one round in flight, so a slow vendor lookup of a pending admission no longer delays the startup checks of unrelated agent requests.
