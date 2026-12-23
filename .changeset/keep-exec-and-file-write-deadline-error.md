---
"ownsand-cli": patch
---

Keep the deadline error and exit status `1` when a command deadline expires during `sandbox exec` or `file write`, instead of reporting an interruption with status `130`. Ctrl-C still exits with status `130`, and a guest exec timeout still exits with status `124` in text mode.
