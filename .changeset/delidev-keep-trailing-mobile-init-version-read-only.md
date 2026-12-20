---
"@apps/delidev": patch
---

Keep `tauri android init` and `tauri ios init` read-only when a help or version flag such as `--version`, `-V` or `-hv` follows `init`. The wrapper no longer writes the pending icon marker for these queries, so a later real init does not replace customized launcher icons.
