---
"@servers/sandrun-api": patch
---

Bound the inline cleanup of an earlier pending Devin admission by the watch stream's rotation deadline, so a slow transaction status lookup or vendor release no longer delays the next queue list. The poller settles the unfinished marker.
