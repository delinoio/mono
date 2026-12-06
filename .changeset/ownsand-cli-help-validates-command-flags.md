---
"ownsand-cli": patch
---

Validate the flags of the command behind a root help alias, so `ownsand --help org list --bogus` exits with `2` and a diagnostic instead of printing the usage.
