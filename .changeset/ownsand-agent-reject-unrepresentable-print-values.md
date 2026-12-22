---
"ownsand-agent": patch
---

`ownsand-agent service print` on Windows now fails when a setting holds a character that Command Prompt would change in the printed `reg.exe` command: a double quote, a control character, or exclamation marks with delayed expansion. Use `ownsand-agent service install` for those settings.
