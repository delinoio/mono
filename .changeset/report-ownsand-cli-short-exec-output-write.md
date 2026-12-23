---
"ownsand-cli": patch
---

Fail `sandbox exec` with exit status 1 and `short write` when a writer takes fewer bytes of the raw guest output than given, without an error.
