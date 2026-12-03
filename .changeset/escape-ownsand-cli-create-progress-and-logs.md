---
"ownsand-cli": patch
---

Escape control characters in the `sandbox create` progress line and in `--verbose` log records, so a server-supplied value cannot move the cursor or forge a line on standard error.
