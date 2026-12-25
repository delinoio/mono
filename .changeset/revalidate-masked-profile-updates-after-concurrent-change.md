---
"@servers/sandrun-api": patch
---

Reapply the mask of `UpdateRunnerProfile` to the current profile when a concurrent update changed the profile after the API read it and the mask failed validation on the earlier read. The API no longer returns `invalid_argument` for a mask that is valid on the current profile. A mask that the current profile still rejects keeps `invalid_argument`, and the three-attempt limit with `failed_precondition` is unchanged.
