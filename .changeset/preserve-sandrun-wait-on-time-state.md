---
"sandrun-cli": patch
---

Keep the last on-time dev session state when a wait ends at its deadline. A poll reply that completes at or after the deadline no longer replaces that state or makes the wait succeed.
