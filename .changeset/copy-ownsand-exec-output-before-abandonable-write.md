---
"ownsand-cli": patch
---

Copy `sandbox exec` output before a write that can be abandoned after an interrupt, so that the unfinished write never reads a buffer that the caller reuses.
