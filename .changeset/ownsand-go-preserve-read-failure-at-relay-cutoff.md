---
"ownsand-cli": patch
"sandrun-api": patch
---

Keep the first failure of a relay file read when an unaccepted continuation ends cleanly at the recovery cutoff. The read now ends with the recovery deadline error that wraps that failure instead of `errNotAccepted`.
