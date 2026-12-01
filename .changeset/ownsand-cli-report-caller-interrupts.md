---
"ownsand-cli": patch
---

Return exit status 130 and print `error: interrupted` when Ctrl-C cancels sandbox creation during its API request or login during device-token polling.
