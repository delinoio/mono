---
"sandrun-api": patch
---

Skip Cursor list rows and Devin queue entries that have no request or session ID before admission. SandRun no longer creates an admission record or sends a claim for them, and valid entries on the same and later pages are still admitted.
