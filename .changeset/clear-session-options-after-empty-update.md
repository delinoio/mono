---
"sandcrew-console": patch
---

The session options dialog no longer shows stale controls after the agent clears its config options. An empty update from the transcript now removes the controls even when the session metadata still lists older options. The metadata supplies the options only before the first update.
