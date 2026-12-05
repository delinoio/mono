---
"ownsand-cli": patch
---

Exit with status 130 and `error: interrupted` when an interrupt (Ctrl-C) cancels the wait of `ownsand sandbox create`, as it already does for the create request. Before, the wait ended with exit status 1 and `error: context canceled`. A cancellation that the server reports and a command deadline still exit with status 1.
