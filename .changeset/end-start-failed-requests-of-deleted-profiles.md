---
"sandrun-api": patch
---

End a request with the profile-deleted reason when its runner fails to start after the runner profile was deleted, instead of requeueing it without a profile.
