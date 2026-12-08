---
"sandrun-cli": patch
---

Remove the guest download archive right after the SDK has read it completely and before local extraction, so a concurrent download of the workspace parent cannot pack the leftover archive.
