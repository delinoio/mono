---
"ownsand-cli": patch
---

Validate the global flags after the command group when a help alias comes first, so `ownsand --help org --format yaml` exits with status 2 and the unknown-format diagnostic instead of printing the usage.
