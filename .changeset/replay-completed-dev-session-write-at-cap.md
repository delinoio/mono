---
"sandrun-api": patch
---

Let the final chunk of a finished dev session file write replay its retained result while the sandbox has the maximum number of open writes. A new write at the limit is still rejected.
