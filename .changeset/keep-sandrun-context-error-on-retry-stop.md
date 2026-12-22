---
"sandrun-cli": patch
---

A `sandrun` wait for a dev session now reports the cancellation or deadline of the caller, not a temporary server error, when the caller ends the wait while that error is handled.
