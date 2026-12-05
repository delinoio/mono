---
"ownsand-cli": patch
---

Report an interrupted `file write` as possibly completed once its source reader returned end of file, because the final chunk may already have been published in the sandbox, instead of claiming that the write was not finished.
