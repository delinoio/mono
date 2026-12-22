---
"ownsand-cli": patch
---

Keep the deadline error and exit status `1` when a command deadline expires while `member accept` waits for the invitation secret. Ctrl-C still exits with status `130`.
