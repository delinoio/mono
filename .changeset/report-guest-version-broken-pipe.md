---
"ownsand-agent": patch
---

Report a closed standard output pipe when `ownsand-guest --version` cannot write the version, instead of ending from SIGPIPE without a diagnostic.
