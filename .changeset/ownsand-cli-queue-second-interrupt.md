---
"ownsand-cli": patch
---

Keep a second Ctrl-C that arrives before the CLI handled the first one, so that it still ends a command that does not return.
