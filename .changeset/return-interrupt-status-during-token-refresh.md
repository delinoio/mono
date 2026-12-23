---
"ownsand-cli": patch
---

Exit with status `130` and `error: interrupted` when Ctrl-C cancels the automatic Logto token refresh or the wait for a rotated refresh token, instead of status `1` and a credential diagnostic. A refresh failure with an active command context keeps status `1`.
