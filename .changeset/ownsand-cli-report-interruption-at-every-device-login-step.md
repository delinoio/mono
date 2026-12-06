---
"ownsand-cli": patch
---

Exit with status 130 and `error: interrupted` when an interrupt (Ctrl-C) cancels the device authorization request or the refresh grant of `ownsand login`, as it already does for the token polling. Before, those steps ended with exit status 1 and `error: logto: ...: context canceled`. Neither step stores credentials.
