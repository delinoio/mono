---
"sandrun-cli": patch
---

Count the acknowledged inspect-list bytes in the sync `BytesSent` result and progress values. A retry of an unverified created file whose incoming digest is not in the record now fails with `failed_precondition` before it applies anything, instead of overwriting guest content.
