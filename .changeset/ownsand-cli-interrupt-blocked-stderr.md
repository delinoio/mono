---
"ownsand-cli": patch
---

Finish `ownsand sandbox exec` on the first Ctrl-C while standard error is blocked, instead of waiting for a warning, an interrupt diagnostic or a `--verbose` record to be written.
